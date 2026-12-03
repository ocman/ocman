package server

import (
	"context"
	"encoding/json"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/sessioncatalog"
	"github.com/ocman/ocman/internal/state/statetest"
)

// setActivityDebounceWindow shortens the debounce window for one test and
// restores it afterwards.
func setActivityDebounceWindow(t *testing.T, d time.Duration) {
	old := activityDebounceWindow
	activityDebounceWindow = d
	t.Cleanup(func() { activityDebounceWindow = old })
}

// activityTestServer returns a server whose sessions resolve through a
// counting catalogue seam, plus the canonical session ID and the lookup
// counter. The seam replaces only the catalogue read; identity resolution
// still runs the real code against the real row.
func activityTestServer(t *testing.T) (*Server, string, *atomic.Int64) {
	t.Helper()
	s, reg := newSessionsTestServer(t)
	eventConnection(t, reg, "cnx_expected", "local", "retained")
	id := eventCatalogueRow(t, s, "local", "retained")
	catalogue, err := sessioncatalog.New(s.stateDB)
	if err != nil {
		t.Fatal(err)
	}
	lookups := &atomic.Int64{}
	s.canonicalRow = func(ctx context.Context, id string) (sessioncatalog.Session, error) {
		lookups.Add(1)
		return catalogue.GetCanonical(ctx, id)
	}
	return s, id, lookups
}

func activityPayload(t *testing.T, platform, id string, timeUpdated int64) []byte {
	t.Helper()
	data, err := json.Marshal(map[string]any{"sessionID": id, "platform": platform, "timeUpdated": timeUpdated})
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func deliveredActivities(t *testing.T, sub *broadcastSub) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, ev := range sub.takeBatch() {
		if ev.event != "ocman.session.activity" {
			continue
		}
		var payload map[string]any
		if err := json.Unmarshal(ev.data, &payload); err != nil {
			t.Fatalf("undecodable activity: %s", ev.data)
		}
		out = append(out, payload)
	}
	return out
}

// A token-level burst for one session publishes at most one broadcast per
// debounce window and pays the catalogue identity read with it. Before the
// debounce each of the 200 events ran the full pipeline (reproducer
// observed 200 deliveries).
func TestSessionActivityBurstCoalescesToOneBroadcast(t *testing.T) {
	setActivityDebounceWindow(t, 60*time.Millisecond)
	s, id, lookups := activityTestServer(t)
	sub, stop := s.broadcastHub.subscribe()
	defer stop()
	for i := int64(1); i <= 200; i++ {
		s.broadcastGlobalEvent("ocman.session.activity", activityPayload(t, "claudecode", id, i))
	}
	time.Sleep(4 * activityDebounceWindow)
	got := deliveredActivities(t, sub)
	if len(got) < 1 || len(got) > 2 { // 2 only if the burst straddles a window boundary
		t.Fatalf("200-event burst published %d activity broadcasts, want 1-2", len(got))
	}
	if n := lookups.Load(); n != int64(len(got)) {
		t.Fatalf("burst ran %d catalogue identity reads for %d broadcasts", n, len(got))
	}
	last := got[len(got)-1]
	if last["timeUpdated"].(float64) != 200 || last["platform"] != "cnx_expected" {
		t.Fatalf("final broadcast is not the latest canonical event: %v", last)
	}
}

// The window close publishes the newest stored timeUpdated, never an
// older one, and an open window delivers nothing early.
func TestSessionActivityDebounceDefersAndKeepsLatest(t *testing.T) {
	t.Run("defers", func(t *testing.T) {
		setActivityDebounceWindow(t, time.Hour) // must not fire during the test
		s, id, lookups := activityTestServer(t)
		sub, stop := s.broadcastHub.subscribe()
		defer stop()
		s.broadcastGlobalEvent("ocman.session.activity", activityPayload(t, "claudecode", id, 1))
		if got := deliveredActivities(t, sub); len(got) != 0 || lookups.Load() != 0 {
			t.Fatalf("activity bypassed the open debounce window: %d broadcasts, %d lookups", len(got), lookups.Load())
		}
	})
	t.Run("keeps latest", func(t *testing.T) {
		setActivityDebounceWindow(t, 60*time.Millisecond)
		s, id, lookups := activityTestServer(t)
		sub, stop := s.broadcastHub.subscribe()
		defer stop()
		for i := int64(1); i <= 3; i++ {
			s.broadcastGlobalEvent("ocman.session.activity", activityPayload(t, "claudecode", id, i))
		}
		time.Sleep(4 * activityDebounceWindow)
		got := deliveredActivities(t, sub)
		if len(got) != 1 {
			t.Fatalf("three events in one window published %d broadcasts, want 1", len(got))
		}
		if got[0]["timeUpdated"].(float64) != 3 {
			t.Fatalf("window closed on a stale payload: %v", got[0])
		}
		if lookups.Load() != 1 {
			t.Fatalf("one broadcast ran %d catalogue reads", lookups.Load())
		}
	})
}

// Status, idle and permission edges deliver synchronously while an
// activity window is open for the same session; nothing queues behind
// the debounce.
func TestSessionEdgesBypassActivityDebounce(t *testing.T) {
	setActivityDebounceWindow(t, time.Hour) // the deferred activity must never arrive here
	s := &Server{broadcastHub: newBroadcastHub()}
	sub, stop := s.broadcastHub.subscribe()
	defer stop()
	edge := func(event, data string, want string) {
		s.broadcastGlobalEvent(event, []byte(data))
		batch := sub.takeBatch()
		if len(batch) != 1 || batch[0].event != want {
			t.Fatalf("%s was not delivered immediately: %d events", event, len(batch))
		}
	}
	s.broadcastGlobalEvent("ocman.session.activity", []byte(`{"sessionID":"s1","platform":"fake","timeUpdated":1}`))
	edge("ocman.session.changed", `{"platform":"fake","sessionID":"s1","patch":{"status":"busy"}}`, "ocman.session.changed")
	edge("ocman.session.idle", `{"sessionID":"s1"}`, "ocman.session.idle")
	edge("ocman.permission.resolved", `{"platform":"fake","sessionID":"s1","permissionId":"p1","reason":"replied"}`, "ocman.permission.resolved")
	if got := deliveredActivities(t, sub); len(got) != 0 {
		t.Fatalf("activity for s1 delivered although its window is open: %v", got)
	}
}

// A cancelled server lifetime drops pending payloads instead of publishing
// into teardown.
func TestSessionActivityFlushDroppedAfterShutdown(t *testing.T) {
	setActivityDebounceWindow(t, 10*time.Millisecond)
	s, reg := newSessionsTestServer(t)
	eventConnection(t, reg, "cnx_expected", "local", "retained")
	id := eventCatalogueRow(t, s, "local", "retained")
	stopped, cancel := context.WithCancel(context.Background())
	cancel()
	s.lifetimeCtx = stopped
	sub, stop := s.broadcastHub.subscribe()
	defer stop()
	s.broadcastGlobalEvent("ocman.session.activity", activityPayload(t, "claudecode", id, 7))
	time.Sleep(10 * activityDebounceWindow)
	if got := deliveredActivities(t, sub); len(got) != 0 {
		t.Fatalf("stopped server published activity: %v", got)
	}
}

// A session-less activity payload cannot be coalesced per session and
// publishes inline rather than being dropped.
func TestSessionActivityUnkeyedPayloadPublishesInline(t *testing.T) {
	s := &Server{broadcastHub: newBroadcastHub()}
	sub, stop := s.broadcastHub.subscribe()
	defer stop()
	s.broadcastGlobalEvent("ocman.session.activity", []byte(`{"timeUpdated":1}`))
	batch := sub.takeBatch()
	if len(batch) != 1 || batch[0].event != "ocman.session.activity" {
		t.Fatalf("unkeyed activity was not published inline: %d events", len(batch))
	}
}

// Concurrent producers for different sessions stay independent: each
// session gets its own window and its own latest payload.
func TestSessionActivityDebounceIsPerSession(t *testing.T) {
	setActivityDebounceWindow(t, 40*time.Millisecond)
	s, reg := newSessionsTestServer(t)
	var ids []string
	for _, source := range []string{"src-a", "src-b", "src-c"} {
		eventConnection(t, reg, "cnx_"+source, "local", source)
		ids = append(ids, eventCatalogueRow(t, s, "local", source))
	}
	sub, stop := s.broadcastHub.subscribe()
	defer stop()
	var wg sync.WaitGroup
	for i, id := range ids {
		wg.Add(1)
		go func(i int, id string) {
			defer wg.Done()
			for j := int64(1); j <= 50; j++ {
				s.broadcastGlobalEvent("ocman.session.activity", activityPayload(t, "claudecode", id, int64(i*100)+j))
			}
		}(i, id)
	}
	wg.Wait()
	time.Sleep(4 * activityDebounceWindow)
	got := deliveredActivities(t, sub)
	if len(got) != len(ids) {
		t.Fatalf("three sessions published %d broadcasts, want 3", len(got))
	}
	seen := map[float64]bool{}
	for _, payload := range got {
		seen[payload["timeUpdated"].(float64)] = true
	}
	for i := range ids {
		if !seen[float64(i*100+50)] {
			t.Fatalf("session %s lost its latest activity: %v", ids[i], seen)
		}
	}
}

// benchActivityServer is a benchmark fixture: one canonical session whose
// identity resolves through the real catalogue on a temporary state.db.
func benchActivityServer(b *testing.B) (*Server, []byte) {
	b.Helper()
	stDB := statetest.Open(b, ModuleSchemas()...)
	reg := platforms.NewRegistry()
	s := New(nil, stDB, "127.0.0.1:0", reg, nil)
	p := &connectionEventPlatform{compactEventPlatform: &compactEventPlatform{fakePlatform: &fakePlatform{PlatformID: "claudecode"}}, owner: "local", source: "bench"}
	if err := reg.RegisterConnection(platforms.ID("cnx_bench"), p); err != nil {
		b.Fatal(err)
	}
	catalogue, err := sessioncatalog.New(s.stateDB)
	if err != nil {
		b.Fatal(err)
	}
	ctx := context.Background()
	if _, err := catalogue.Reconcile(ctx, sessioncatalog.Source{OwnerID: "local", Platform: "claudecode", SourceKey: "bench"}, []sessioncatalog.NativeSession{{ID: "native", Directory: "/project", Title: "title"}}); err != nil {
		b.Fatal(err)
	}
	row, err := catalogue.FindBinding(ctx, sessioncatalog.Binding{OwnerID: "local", Platform: "claudecode", SourceKey: "bench", NativeID: "native"})
	if err != nil {
		b.Fatal(err)
	}
	data, err := json.Marshal(map[string]any{"sessionID": row.ID, "platform": "claudecode", "timeUpdated": 1})
	if err != nil {
		b.Fatal(err)
	}
	return s, data
}

// BenchmarkSessionActivityEvents prices one token-granularity activity
// event at the producer, idle (no subscribers) and with 50 browser
// streams. Before the debounce each call ran the whole pipeline (catalogue
// identity read, re-marshal, fan-out); after it the call is the debounce
// gate and the pipeline runs once per window per session. The debounce
// window is pinned far beyond the bench so no flush lands mid-run.
func BenchmarkSessionActivityEvents(b *testing.B) {
	old := activityDebounceWindow
	activityDebounceWindow = time.Hour
	b.Cleanup(func() { activityDebounceWindow = old })
	for _, browser := range []bool{false, true} {
		name := map[bool]string{false: "idle", true: "browser50"}[browser]
		b.Run(name, func(b *testing.B) {
			s, data := benchActivityServer(b)
			if browser {
				for range 50 {
					_, unsub := s.broadcastHub.subscribe()
					b.Cleanup(unsub)
				}
			}
			b.ReportAllocs()
			for b.Loop() {
				s.broadcastGlobalEvent("ocman.session.activity", data)
			}
		})
	}
}

// BenchmarkSessionActivityWindowClose prices the pipeline one window close
// runs: catalogue identity read, re-marshal, fan-out and history hint
// (post-fix only; this is the cost amortised over a whole window).
func BenchmarkSessionActivityWindowClose(b *testing.B) {
	s, data := benchActivityServer(b)
	b.ReportAllocs()
	for b.Loop() {
		s.publishGlobalEvent("ocman.session.activity", data)
	}
}
