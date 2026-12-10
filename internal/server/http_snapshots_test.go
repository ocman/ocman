package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestHTTPSnapshotsRecoveryInvalidationAndEpoch(t *testing.T) {
	now := time.Now()
	c := httpSnapshots{now: func() time.Time { return now }}
	reads := 0
	read := func() (any, error) { reads++; return []string{"row"}, nil }
	_, first, err := c.get(t.Context(), "scope", read)
	if err != nil {
		t.Fatal(err)
	}
	_, same, _ := c.get(t.Context(), "scope", read)
	if reads != 1 || same != first {
		t.Fatalf("read count %d, versions %q %q", reads, first, same)
	}
	now = now.Add(snapshotRecovery)
	_, recovered, _ := c.get(t.Context(), "scope", read)
	if reads != 2 || recovered != first {
		t.Fatal("recovery must reread but retain unchanged content version")
	}
	c.invalidate()
	_, _, _ = c.get(t.Context(), "scope", read)
	if reads != 3 {
		t.Fatal("invalidation did not reread")
	}
	other := httpSnapshots{}
	_, restarted, _ := other.get(t.Context(), "scope", read)
	if first == restarted {
		t.Fatal("server epoch was reused")
	}
}

func TestHTTPSnapshotAgeTracksAuthoritativeReadNotLastConsumer(t *testing.T) {
	var c httpSnapshots
	_, tag, err := c.get(t.Context(), "scope", func() (any, error) { return "value", nil })
	if err != nil {
		t.Fatal(err)
	}
	c.entries["scope"].at = time.Now().Add(-4 * time.Second)
	if age := c.age("scope", tag); age < 4*time.Second || age > 5*time.Second {
		t.Fatal(age)
	}
	if c.age("scope", "other") != 0 || c.age("missing", tag) != 0 {
		t.Fatal("age crossed snapshot identity")
	}
}

func TestHTTPSnapshotsConcurrentReadersAndCancellation(t *testing.T) {
	var c httpSnapshots
	started, release := make(chan struct{}), make(chan struct{})
	var reads atomic.Int32
	read := func() (any, error) { reads.Add(1); close(started); <-release; return "row", nil }
	var wg sync.WaitGroup
	wg.Go(func() {
		_, _, err := c.get(t.Context(), "scope", read)
		if err != nil {
			t.Error(err)
		}
	})
	<-started
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, _, err := c.get(ctx, "scope", read); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation: %v", err)
	}
	for range 20 {
		wg.Go(func() {
			if _, _, err := c.get(t.Context(), "scope", read); err != nil {
				t.Error(err)
			}
		})
	}
	close(release)
	wg.Wait()
	if reads.Load() != 1 {
		t.Fatalf("read count %d", reads.Load())
	}
}

func TestHTTPSnapshotsDoNotPublishInvalidatedOrFailedReads(t *testing.T) {
	for _, fail := range []bool{false, true} {
		var c httpSnapshots
		_, tag, err := c.get(t.Context(), "scope", func() (any, error) {
			c.invalidate()
			if fail {
				return nil, errors.New("owner unavailable")
			}
			return "old", nil
		})
		if tag != "" || (err != nil) != fail || len(c.entries) != 0 {
			t.Fatalf("published invalidated response %q, %v", tag, err)
		}
		body, tag, err := c.get(t.Context(), "scope", func() (any, error) { return "new", nil })
		if err != nil || tag == "" || string(body) != "\"new\"\n" {
			t.Fatal("retry did not recover")
		}
	}
}

func TestHTTPSnapshotsBoundRetentionAndSeparateScopes(t *testing.T) {
	var c httpSnapshots
	for i := range snapshotEntryLimit * 2 {
		key := fmt.Sprint(i)
		if _, _, err := c.get(t.Context(), key, func() (any, error) { return key, nil }); err != nil {
			t.Fatal(err)
		}
	}
	if len(c.entries) != snapshotEntryLimit || c.bytes > snapshotByteLimit {
		t.Fatalf("unbounded cache: %d, %d", len(c.entries), c.bytes)
	}
}

func TestHTTPSnapshotsPanicAndSaturationDoNotStrandReaders(t *testing.T) {
	var c httpSnapshots
	func() {
		defer func() {
			if recover() == nil {
				t.Error("expected panic")
			}
		}()
		_, _, _ = c.get(t.Context(), "panic", func() (any, error) { panic("read failure") })
	}()
	if len(c.entries) != 0 {
		t.Fatal("panicked read retained a loading slot")
	}
	for i := range snapshotEntryLimit {
		c.entries[fmt.Sprint(i)] = &httpSnapshot{done: make(chan struct{})}
	}
	body, tag, err := c.get(t.Context(), "overflow", func() (any, error) { return "uncached", nil })
	if err != nil || tag != "" || string(body) != "\"uncached\"\n" {
		t.Fatalf("saturated response %s, %q, %v", body, tag, err)
	}
}

func TestSnapshotMutationFenceAndEventInvalidations(t *testing.T) {
	for _, event := range []string{"ocman.session.changed", "ocman.session.idle", "ocman.permission.resolved", "ocman.question.resolved", "ocman.projects.changed", "ocman.settings.changed", "ocman.inbox.changed"} {
		s := &Server{}
		s.broadcastGlobalEvent(event, nil)
		switch event {
		case "ocman.session.changed":
			if s.sessionSnapshots.visible.IsZero() {
				t.Errorf("%s did not record a coalesced invalidation", event)
			}
		default:
			// Attention events trigger immediate client rechecks; their
			// fence must be visible before the fan-out.
			if s.sessionSnapshots.version != 1 || !s.sessionSnapshots.visible.IsZero() {
				t.Errorf("%s did not fence synchronously (version=%d)", event, s.sessionSnapshots.version)
			}
		}
	}
	s := &Server{}
	s.broadcastGlobalEvent("ocman.session.activity", nil)
	if !s.sessionSnapshots.visible.IsZero() || s.sessionSnapshots.version != 0 {
		t.Fatal("per-token activity invalidated snapshots")
	}
	h := s.invalidateSessionWrites(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		if s.sessionSnapshots.version != 0 {
			t.Error("unconfirmed mutation invalidated the cache")
		}
	}))
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/api/project/archive", nil))
	if s.sessionSnapshots.version != 1 {
		t.Fatal("missing completion fence")
	}
	denied := s.invalidateSessionWrites(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusUnauthorized) }))
	denied.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/api/project/archive", nil))
	if s.sessionSnapshots.version != 1 {
		t.Fatal("unauthenticated request flushed snapshots")
	}
}

// A burst of broadcast events interleaved with polls cools the snapshot
// cache exactly once, when the invalidation window closes. Before the
// coalescing fix each event bumped the version and every interleaved poll
// rebuilt (reproducer observed 10 rebuilds for 200 events).
func TestEventInvalidationsCoalesceToOneRebuild(t *testing.T) {
	old := snapshotInvalidationWindow
	snapshotInvalidationWindow = 300 * time.Millisecond
	t.Cleanup(func() { snapshotInvalidationWindow = old })
	now := time.Now()
	s := &Server{}
	s.sessionSnapshots.now = func() time.Time { return now }
	reads := 0
	read := func() (any, error) { reads++; return []string{"row"}, nil }
	if _, _, err := s.sessionSnapshots.get(t.Context(), "scope", read); err != nil {
		t.Fatal(err)
	}
	for i := range 200 { // 200-event burst with 10 polls, all inside one window
		s.broadcastGlobalEvent("ocman.session.changed", nil)
		now = now.Add(time.Millisecond)
		if i%20 == 0 {
			if _, _, err := s.sessionSnapshots.get(t.Context(), "scope", read); err != nil {
				t.Fatal(err)
			}
		}
	}
	if reads != 1 {
		t.Fatalf("event burst rebuilt the snapshot %d times during the window, want 0", reads-1)
	}
	now = now.Add(snapshotInvalidationWindow)
	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() {
			if _, _, err := s.sessionSnapshots.get(t.Context(), "scope", read); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if reads != 2 {
		t.Fatalf("window close caused %d rebuilds, want exactly 1 shared by all readers", reads-1)
	}
}

// A polling client whose ETag still names the warm body is answered with
// 304 without recomputing it, even while event invalidations are pending.
// Once the window closes, the due bump forces one recompute and the 304
// is decided on the fresh body.
func TestSnapshotETagSkipsRebuildWhileInvalidationPending(t *testing.T) {
	old := snapshotInvalidationWindow
	snapshotInvalidationWindow = 300 * time.Millisecond
	t.Cleanup(func() { snapshotInvalidationWindow = old })
	now := time.Now()
	s := &Server{}
	s.sessionSnapshots.now = func() time.Time { return now }
	reads := 0
	read := func() (any, error) { reads++; return []string{"row"}, nil }
	request := func(match string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, "/api/sessions/notify?sinceHours=24", nil)
		if match != "" {
			r.Header.Set("If-None-Match", match)
		}
		rr := httptest.NewRecorder()
		s.writeSessionSnapshot(rr, r, read)
		return rr
	}
	first := request("")
	etag := first.Header().Get("ETag")
	if first.Code != http.StatusOK || etag == "" || reads != 1 {
		t.Fatalf("warm-up: code=%d etag=%q reads=%d", first.Code, etag, reads)
	}
	s.broadcastGlobalEvent("ocman.session.changed", nil)
	now = now.Add(10 * time.Millisecond)
	if rr := request(etag); rr.Code != http.StatusNotModified || reads != 1 {
		t.Fatalf("revalidation rebuilt the snapshot: code=%d reads=%d", rr.Code, reads)
	}
	if age := request(etag).Header().Get("X-Ocman-Snapshot-Age-Ms"); age == "" {
		t.Fatal("304 lost the snapshot age header")
	}
	now = now.Add(snapshotInvalidationWindow)
	if rr := request(etag); rr.Code != http.StatusNotModified || reads != 2 {
		t.Fatalf("due invalidation did not force exactly one recompute: code=%d reads=%d", rr.Code, reads)
	}
}

func BenchmarkSharedHTTPSnapshot(b *testing.B) {
	rows := make([]string, 500)
	for i := range rows {
		rows[i] = fmt.Sprintf("session-%d", i)
	}
	for _, shared := range []bool{false, true} {
		b.Run(fmt.Sprint(shared), func(b *testing.B) {
			var c httpSnapshots
			b.ReportAllocs()
			for range b.N {
				if !shared {
					c.invalidate()
				}
				_, _, _ = c.get(b.Context(), "scope", func() (any, error) { return rows, nil })
			}
		})
	}
}

// BenchmarkSnapshotEventRevalidation prices the 10s sidebar/notify poll
// during an event burst: one broadcast event immediately before each ETag
// revalidation, with the cache clock pinned so the invalidation window
// never closes. Before the coalescing fix every revalidation rebuilt the
// full body; after it the revalidation is a warm match until the window
// is due. Identical on base and the debounce branch, so run both.
func BenchmarkSnapshotEventRevalidation(b *testing.B) {
	rows := make([]string, 500)
	for i := range rows {
		rows[i] = fmt.Sprintf("session-%d", i)
	}
	s := &Server{}
	pinned := time.Now()
	s.sessionSnapshots.now = func() time.Time { return pinned }
	read := func() (any, error) { return rows, nil }
	warm := httptest.NewRequest(http.MethodGet, "/api/sessions/notify?sinceHours=24", nil)
	rr := httptest.NewRecorder()
	s.writeSessionSnapshot(rr, warm, read)
	etag := rr.Header().Get("ETag")
	b.ReportAllocs()
	for b.Loop() {
		s.broadcastGlobalEvent("ocman.session.changed", nil)
		r := httptest.NewRequest(http.MethodGet, "/api/sessions/notify?sinceHours=24", nil)
		r.Header.Set("If-None-Match", etag)
		s.writeSessionSnapshot(httptest.NewRecorder(), r, read)
	}
}

// A due-but-unconsumed invalidation is never extended by later events:
// otherwise sustained streaming could postpone the bump and make snapshot
// staleness outlive one window indefinitely.
func TestDueInvalidationIsNotExtendedByLaterEvents(t *testing.T) {
	old := snapshotInvalidationWindow
	snapshotInvalidationWindow = 300 * time.Millisecond
	t.Cleanup(func() { snapshotInvalidationWindow = old })
	now := time.Now()
	c := httpSnapshots{now: func() time.Time { return now }}
	reads := 0
	read := func() (any, error) { reads++; return []string{"row"}, nil }
	if _, _, err := c.get(t.Context(), "scope", read); err != nil {
		t.Fatal(err)
	}
	c.invalidateSoon()
	now = now.Add(400 * time.Millisecond) // due, no reader arrived yet
	c.invalidateSoon()                    // must not push the due bump out
	if _, _, err := c.get(t.Context(), "scope", read); err != nil {
		t.Fatal(err)
	}
	if reads != 2 {
		t.Fatalf("a due invalidation was postponed by a later event: reads=%d", reads)
	}
	if _, _, err := c.get(t.Context(), "scope", read); err != nil {
		t.Fatal(err)
	}
	if reads != 2 {
		t.Fatalf("second read after the consumed bump did not hit the cache: reads=%d", reads)
	}
}

// A committed mutation fences publication immediately; its version bump
// subsumes the pending event invalidation so no second bump follows.
func TestImmediateInvalidateSubsumesPendingInvalidation(t *testing.T) {
	old := snapshotInvalidationWindow
	snapshotInvalidationWindow = 300 * time.Millisecond
	t.Cleanup(func() { snapshotInvalidationWindow = old })
	now := time.Now()
	c := httpSnapshots{now: func() time.Time { return now }}
	reads := 0
	read := func() (any, error) { reads++; return []string{"row"}, nil }
	if _, _, err := c.get(t.Context(), "scope", read); err != nil {
		t.Fatal(err)
	}
	c.invalidateSoon()
	now = now.Add(time.Millisecond)
	c.invalidate()
	if _, _, err := c.get(t.Context(), "scope", read); err != nil {
		t.Fatal(err)
	}
	if reads != 2 {
		t.Fatalf("immediate invalidation did not fence: %d reads", reads)
	}
	now = now.Add(2 * snapshotInvalidationWindow)
	if _, _, err := c.get(t.Context(), "scope", read); err != nil {
		t.Fatal(err)
	}
	if reads != 2 {
		t.Fatal("subsumed pending invalidation fired a second bump")
	}
}

func TestHTTPSnapshotGzippedDoesNotInstallStaleBytesAcrossRefresh(t *testing.T) {
	var c httpSnapshots
	v1Body := map[string]string{"v": string(make([]byte, 5000))}
	body1, etag1, err := c.get(t.Context(), "scope", func() (any, error) { return v1Body, nil })
	if err != nil {
		t.Fatal(err)
	}
	c.invalidate()

	started, release := make(chan struct{}), make(chan struct{})
	var body2 []byte
	var etag2 string
	var wg sync.WaitGroup
	wg.Go(func() {
		var err error
		body2, etag2, err = c.get(t.Context(), "scope", func() (any, error) {
			close(started)
			<-release
			return map[string]string{"v": "v2-" + string(make([]byte, 5000))}, nil
		})
		if err != nil {
			t.Error(err)
		}
	})
	<-started

	// While refresh is in flight, a late caller with old etag1 must not install
	// old gzip bytes onto the refreshing entry.
	_ = c.gzipped("scope", etag1, body1)
	close(release)
	wg.Wait()

	if etag2 == "" || etag2 == etag1 {
		t.Fatalf("expected fresh etag2, got %q", etag2)
	}
	gz2 := c.gzipped("scope", etag2, body2)
	want2 := gzipSnapshot(body2)
	if string(gz2) != string(want2) {
		t.Fatalf("served stale gzip bytes under new etag2")
	}
}
