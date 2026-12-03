package server

import (
	"context"
	"encoding/json"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/sessioncatalog"
)

// activityEventPayload builds an activity event in the adapter wire shape:
// the autoapprove watcher marshals exactly sessionID, platform and
// timeUpdated for token-granularity activity.
func activityEventPayload(sessionID string, timeUpdated int64) []byte {
	data, _ := json.Marshal(map[string]any{
		"sessionID":   sessionID,
		"platform":    "opencode",
		"timeUpdated": timeUpdated,
	})
	return data
}

// readActivityBatch drains the subscriber until one full quiet period
// passes without a new message, so the test can group what arrived per
// debounce window.
func readActivityBatch(sub *broadcastSub, quiet time.Duration) []broadcastEvent {
	var batch []broadcastEvent
	for {
		select {
		case ev := <-sub.ch:
			if ev.event == "ocman.session.activity" {
				batch = append(batch, ev)
			}
		case <-time.After(quiet):
			return batch
		}
	}
}

func TestSessionActivityFlushesOneEventPerWindow(t *testing.T) {
	srv := &Server{broadcastHub: newBroadcastHub()}
	sub, unsubscribe := srv.broadcastHub.subscribe()
	defer unsubscribe()

	const burst = 200
	for i := range burst {
		srv.broadcastGlobalEvent("ocman.session.activity",
			activityEventPayload("s1", int64(1_700_000_000+i)))
	}
	if got := len(readActivityBatch(sub, 50*time.Millisecond)); got != 0 {
		t.Fatalf("activity broadcasts during burst: %d, want 0 (debounced into one per window)", got)
	}
	// A poll inside the window is served warm: activity never invalidates
	// snapshots, the browser applies timeUpdated from the event itself.
	if srv.sessionSnapshots.version != 0 || !srv.sessionSnapshots.visible.IsZero() {
		t.Fatal("activity events touched the snapshot fence")
	}

	srv.closeAllActivityWindows()
	activity := readActivityBatch(sub, 50*time.Millisecond)
	if len(activity) != 1 {
		t.Fatalf("activity broadcasts after window close: %d, want exactly 1", len(activity))
	}
	// The one broadcast carries the newest timeUpdated seen during the
	// window, not the one that opened it.
	var payload struct {
		SessionID   string `json:"sessionID"`
		TimeUpdated int64  `json:"timeUpdated"`
	}
	if err := json.Unmarshal(activity[0].data, &payload); err != nil {
		t.Fatal(err)
	}
	if payload.SessionID != "s1" || payload.TimeUpdated != 1_700_000_199 {
		t.Fatalf("window broadcast payload: %+v, want s1 at %d (latest event wins)",
			payload, 1_700_000_199)
	}

	// A later event opens a fresh window.
	srv.broadcastGlobalEvent("ocman.session.activity", activityEventPayload("s1", 1_700_000_500))
	srv.closeAllActivityWindows()
	if got := len(readActivityBatch(sub, 50*time.Millisecond)); got != 1 {
		t.Fatalf("activity broadcasts after later event: %d, want exactly 1", got)
	}
}

// The window closes on its own timer, not only when someone forces it:
// a quiet stream must not hold the last event hostage forever.
func TestSessionActivityWindowClosesOnItsOwn(t *testing.T) {
	srv := &Server{broadcastHub: newBroadcastHub()}
	sub, unsubscribe := srv.broadcastHub.subscribe()
	defer unsubscribe()

	srv.broadcastGlobalEvent("ocman.session.activity", activityEventPayload("s1", 1_700_000_001))
	if got := len(readActivityBatch(sub, 50*time.Millisecond)); got != 0 {
		t.Fatalf("activity broadcast before window close: %d, want 0", got)
	}
	activity := readActivityBatch(sub, activityDebounceWindow + 100*time.Millisecond)
	if len(activity) != 1 {
		t.Fatalf("activity broadcasts after the window elapsed: %d, want exactly 1", len(activity))
	}
}

// The catalogue identity read that publishes a session event ran per token
// before the debounce; it now runs once per window.
func TestSessionActivityBoundsIdentityReadsToOnePerWindow(t *testing.T) {
	srv, _ := newSessionsTestServer(t)
	var reads atomic.Int64
	srv.canonicalRow = func(_ context.Context, _ string) (sessioncatalog.Session, error) {
		reads.Add(1)
		return sessioncatalog.Session{}, sessioncatalog.ErrNotFound
	}

	for i := range 200 {
		srv.broadcastGlobalEvent("ocman.session.activity",
			activityEventPayload("s1", int64(1_700_000_000+i)))
	}
	if got := reads.Load(); got != 0 {
		t.Fatalf("identity reads during burst: %d, want 0", got)
	}
	srv.closeAllActivityWindows()
	if got := reads.Load(); got != 1 {
		t.Fatalf("identity reads after window close: %d, want exactly 1", got)
	}
}

func TestSessionActivityTerminalEventsFlushImmediately(t *testing.T) {
	srv := &Server{broadcastHub: newBroadcastHub()}
	sub, unsubscribe := srv.broadcastHub.subscribe()
	defer unsubscribe()

	for _, typ := range []string{"session.idle", "session.error", "session.deleted"} {
		data, _ := json.Marshal(map[string]any{
			"sessionID":   "s1",
			"platform":    "opencode",
			"timeUpdated": int64(1_700_000_001),
			"type":        typ,
		})
		srv.broadcastGlobalEvent("ocman.session.activity", data)
		if got := len(readActivityBatch(sub, 50*time.Millisecond)); got != 1 {
			t.Fatalf("terminal %s: %d broadcasts, want exactly 1 (no deferred window)", typ, got)
		}
	}
}

// Completion and status reach the browser as their own events, not as an
// activity type, so an open activity window must never delay them.
func TestSessionActivityWindowDoesNotDelayStatusEvents(t *testing.T) {
	srv := &Server{broadcastHub: newBroadcastHub()}
	sub, unsubscribe := srv.broadcastHub.subscribe()
	defer unsubscribe()

	srv.broadcastGlobalEvent("ocman.session.activity", activityEventPayload("s1", 1_700_000_001))
	status, _ := json.Marshal(map[string]any{
		"sessionID": "s1", "platform": "opencode", "patch": map[string]string{"status": "idle"},
	})
	srv.broadcastGlobalEvent("ocman.session.status", status)

	deadline := time.After(2 * time.Second)
	for {
		select {
		case ev := <-sub.ch:
			if ev.event == "ocman.session.status" {
				return
			}
		case <-deadline:
			t.Fatal("status event was held behind an open activity window")
		}
	}
}

// An event that cannot be attributed to a session must not be swallowed by
// the debounce: it publishes through the normal path unchanged.
func TestSessionActivityUnattributableEventsPublishImmediately(t *testing.T) {
	srv := &Server{broadcastHub: newBroadcastHub()}
	sub, unsubscribe := srv.broadcastHub.subscribe()
	defer unsubscribe()

	srv.broadcastGlobalEvent("ocman.session.activity", []byte(`{"timeUpdated":1}`))
	if got := len(readActivityBatch(sub, 50*time.Millisecond)); got != 1 {
		t.Fatalf("unattributable activity: %d broadcasts, want exactly 1", got)
	}
}

// TestSessionActivityStopDropsPendingAndAdmitsNoMore covers the shutdown
// contract: pending window state is dropped without publishing, and
// post-stop broadcasts fall through to immediate publication instead of
// arming timers that would outlive the worker wait.
func TestSessionActivityStopDropsPendingAndAdmitsNoMore(t *testing.T) {
	srv := &Server{broadcastHub: newBroadcastHub()}
	sub, unsubscribe := srv.broadcastHub.subscribe()
	defer unsubscribe()
	var deferred atomic.Int32
	srv.activityGate.publish = func(_ string, _ []byte) { deferred.Add(1) }

	srv.broadcastGlobalEvent("ocman.session.activity", activityEventPayload("s1", 1_700_000_001))
	if n := deferred.Load(); n != 0 {
		t.Fatalf("deferred publications before stop: %d, want 0", n)
	}

	srv.stopSessionActivity()
	if n := deferred.Load(); n != 0 {
		t.Fatalf("deferred publications during stop: %d, want 0 (pending dropped)", n)
	}
	if got := len(readActivityBatch(sub, activityDebounceWindow + 50*time.Millisecond)); got != 0 {
		t.Fatalf("activity broadcasts after stop: %d, want 0 (pending dropped)", got)
	}

	// After stop the debounce refuses the event, so it publishes through
	// the normal path rather than being dropped.
	srv.broadcastGlobalEvent("ocman.session.activity", activityEventPayload("s1", 1_700_000_002))
	if got := len(readActivityBatch(sub, 50*time.Millisecond)); got != 1 {
		t.Fatalf("activity broadcasts after stop for a new event: %d, want 1 (fall-through)", got)
	}

	srv.activityGate.mu.Lock()
	pending := len(srv.activityGate.timers)
	srv.activityGate.mu.Unlock()
	if pending != 0 {
		t.Fatalf("timers still armed after stop: %d, want 0", pending)
	}
}

func TestSessionActivityStopJoinsInFlightFlush(t *testing.T) {
	srv := &Server{broadcastHub: newBroadcastHub()}
	entered := make(chan struct{})
	release := make(chan struct{})
	srv.activityGate.publish = func(_ string, _ []byte) {
		close(entered)
		<-release
	}

	// The real timer callback must be the one that enters the publication
	// stub: the join contract covers what shutdown actually waits for.
	srv.broadcastGlobalEvent("ocman.session.activity", activityEventPayload("s1", 1_700_000_001))
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("the debounce timer never published")
	}

	stopped := make(chan struct{})
	go func() {
		srv.stopSessionActivity()
		close(stopped)
	}()
	select {
	case <-stopped:
		t.Fatal("stop returned while a publication was in flight")
	case <-time.After(80 * time.Millisecond):
	}
	close(release)
	<-stopped // stop joined the publication once it completed
}

// BenchmarkSessionActivityEvents measures the full pipeline the way the
// base did: one activity event per session per iteration, windows closed
// within the iteration. Base cost per event was identity SQL + revision +
// fan-out + snapshot invalidation; the debounce trades that for a record
// per event and one publication per window.
func BenchmarkSessionActivityEvents(b *testing.B) {
	for _, subscribers := range []int{0, 50} {
		b.Run(map[int]string{0: "idle", 50: "browser50"}[subscribers], func(b *testing.B) {
			srv := &Server{broadcastHub: newBroadcastHub()}
			var subs []*broadcastSub
			for range subscribers {
				sub, unsubscribe := srv.broadcastHub.subscribe()
				defer unsubscribe()
				subs = append(subs, sub)
			}
			b.ResetTimer()
			for b.Loop() {
				srv.broadcastGlobalEvent("ocman.session.activity", activityEventPayload("s1", 1_700_000_001))
				srv.closeAllActivityWindows()
				for _, sub := range subs {
					for len(sub.ch) > 0 {
						<-sub.ch
					}
				}
			}
		})
	}
}

// BenchmarkSessionActivityRecords measures the hot ingest path alone: the
// cost an adapter pays per token-group event while a window is open.
func BenchmarkSessionActivityRecords(b *testing.B) {
	srv := &Server{broadcastHub: newBroadcastHub()}
	data := activityEventPayload("s1", 1_700_000_001)
	b.Cleanup(func() { srv.stopSessionActivity() })
	b.ResetTimer()
	for b.Loop() {
		srv.broadcastGlobalEvent("ocman.session.activity", data)
	}
}
