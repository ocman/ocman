package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/db"
)

func TestBroadcastSessionTitleCarriesPatch(t *testing.T) {
	srv := &Server{broadcastHub: newBroadcastHub()}
	sub, unsubscribe := srv.broadcastHub.subscribe()
	defer unsubscribe()

	srv.broadcastSessionTitle("claudecode", "s1", "Renamed")
	ev := <-sub.ch
	if ev.event != "ocman.session.changed" || string(ev.data) != `{"patch":{"title":"Renamed"},"platform":"claudecode","revision":1,"sessionID":"s1"}` {
		t.Fatalf("unexpected event: %s %s", ev.event, ev.data)
	}
}

// A session change is stamped with the caller's platform, not OpenCode's.
func TestBroadcastSessionChangedCarriesCallerPlatform(t *testing.T) {
	srv := &Server{broadcastHub: newBroadcastHub()}
	sub, unsubscribe := srv.broadcastHub.subscribe()
	defer unsubscribe()

	srv.broadcastSessionChanged("claudecode", "s1")
	ev := <-sub.ch
	if ev.event != "ocman.session.changed" || string(ev.data) != `{"platform":"claudecode","revision":1,"sessionID":"s1"}` {
		t.Fatalf("unexpected event: %s %s", ev.event, ev.data)
	}
}

// A full buffer must not let a later status patch erase a pending title.
func TestBroadcastHubMergesParkedSessionPatches(t *testing.T) {
	srv := &Server{broadcastHub: newBroadcastHub()}
	sub, unsubscribe := srv.broadcastHub.subscribe()
	defer unsubscribe()
	for i := 0; i < cap(sub.ch); i++ {
		srv.broadcastGlobalEvent("filler", []byte(`{}`))
	}

	srv.broadcastSessionTitle("opencode", "s1", "Renamed")
	srv.broadcastSessionStatus("opencode", "s1", db.StatusBusy)
	pending := sub.drainPending()
	if len(pending) != 1 || string(pending[0].data) != `{"patch":{"status":"busy","title":"Renamed"},"platform":"opencode","revision":2,"sessionID":"s1"}` {
		t.Fatalf("pending = %+v", pending)
	}

	// An identity-only event asks for a refetch, and that request survives
	// a later patch.
	srv.broadcastSessionTitle("opencode", "s1", "Again")
	srv.broadcastSessionChanged("opencode", "s1")
	srv.broadcastSessionStatus("opencode", "s1", db.StatusDone)
	pending = sub.drainPending()
	if len(pending) != 1 || string(pending[0].data) != `{"platform":"opencode","revision":5,"sessionID":"s1"}` {
		t.Fatalf("pending = %+v", pending)
	}
}

func TestBroadcastHubNonBlockingOnFullBuffer(t *testing.T) {
	h := newBroadcastHub()
	_, unsub := h.subscribe()
	defer unsub()

	// Overflow the 16-slot buffer; broadcast must not block.
	done := make(chan struct{})
	go func() {
		for i := 0; i < 100; i++ {
			h.broadcast("e", []byte("d"))
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("broadcast blocked on a full subscriber buffer")
	}
}

// #490: ocman.session.idle and ocman.session.changed drive queue drain,
// notification state, and the sidebar. They are identity-keyed (the
// consumer re-reads state), so on a full buffer they must coalesce
// last-write-wins per session instead of being silently dropped.
func TestBroadcastHubCoalescesSessionEventsOnFullBuffer(t *testing.T) {
	h := newBroadcastHub()
	sub, unsub := h.subscribe()
	defer unsub()

	// Fill the 16-slot buffer with unrelated events so it's full.
	for i := 0; i < 16; i++ {
		h.broadcast("filler", []byte(`{}`))
	}

	// A burst of idle/changed events for two sessions can't fit — they
	// must park last-write-wins per (event, session), not drop.
	h.broadcast("ocman.session.idle", []byte(`{"sessionID":"s1"}`))
	h.broadcast("ocman.session.changed", []byte(`{"sessionID":"s1"}`))
	h.broadcast("ocman.session.changed", []byte(`{"sessionID":"s1","patch":{"status":"busy"}}`))
	h.broadcast("ocman.session.changed", []byte(`{"sessionID":"s2"}`))

	select {
	case <-sub.wake:
	case <-time.After(time.Second):
		t.Fatal("subscriber was never woken for coalesced session events")
	}
	pending := sub.drainPending()
	if len(pending) != 3 {
		t.Fatalf("pending = %d, want 3 (idle s1, changed s1, changed s2)", len(pending))
	}
	byKey := make(map[string]string, len(pending))
	for _, ev := range pending {
		byKey[coalesceKey(ev.event, ev.data)] = string(ev.data)
	}
	// The pending refetch request outlives the later patch: a refetch
	// already re-reads the status the patch carried.
	if got := byKey["ocman.session.changed\x00s1"]; got != `{"sessionID":"s1"}` {
		t.Fatalf("changed s1 payload = %q, want the identity-only refetch request", got)
	}
	if _, ok := byKey["ocman.session.idle\x00s1"]; !ok {
		t.Fatal("idle s1 was dropped instead of parked")
	}
	if _, ok := byKey["ocman.session.changed\x00s2"]; !ok {
		t.Fatal("changed s2 was dropped instead of parked")
	}
}

func TestHandleGlobalEventsStreamsBroadcast(t *testing.T) {
	srv := &Server{broadcastHub: newBroadcastHub()}

	rr := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/events", nil)
	ctx, cancel := context.WithCancel(req.Context())
	req = req.WithContext(ctx)

	// Run the handler in a goroutine; it blocks until ctx is cancelled.
	done := make(chan struct{})
	go func() {
		srv.handleGlobalEvents(rr, req)
		close(done)
	}()

	// Wait for the subscriber to register before broadcasting.
	deadline := time.Now().Add(time.Second)
	for srv.broadcastHub.subscriberCount() == 0 {
		if time.Now().After(deadline) {
			cancel()
			t.Fatal("handler never subscribed")
		}
		time.Sleep(time.Millisecond)
	}

	srv.broadcastGlobalEvent("ocman.permission.resolved", []byte(`{"sessionID":"abc","permissionId":"p1"}`))

	// Give the handler a moment to write, then cancel to end the stream.
	time.Sleep(20 * time.Millisecond)
	cancel()
	<-done

	body := rr.Body.String()
	if !strings.HasPrefix(body, "event: ocman.inbox.changed\n") {
		t.Errorf("missing inbox reconciliation on connection: %q", body)
	}
	if !strings.Contains(body, "event: ocman.permission.resolved") {
		t.Errorf("missing event line in body: %q", body)
	}
	if !strings.Contains(body, `"sessionID":"abc"`) {
		t.Errorf("missing payload in body: %q", body)
	}
	if ct := rr.Header().Get("Content-Type"); ct != "text/event-stream" {
		t.Errorf("Content-Type = %q, want text/event-stream", ct)
	}
}

func TestNavBadgeRevisionFramesRequireBrowserDemand(t *testing.T) {
	srv := testServer(t)
	w := httptest.NewRecorder()
	if err := srv.writeNavBadgeRevision(w, http.NewResponseController(w)); err != nil || w.Body.Len() != 0 {
		t.Fatalf("frame without demand: %q, %v", w.Body, err)
	}
	serveRoutes(t, srv, httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/api/plugins/nav-badges?ownerId=local", nil))
	if err := srv.writeNavBadgeRevision(w, http.NewResponseController(w)); err != nil || w.Body.String() != "event: b\ndata: 0\n\n" {
		t.Fatalf("frame on demand: %q, %v", w.Body, err)
	}
}

// deliver must use the key broadcast computed once per event, not re-parse
// the payload per subscriber.
func TestBroadcastSubDeliverUsesPrecomputedKey(t *testing.T) {
	h := newBroadcastHub()
	sub, unsub := h.subscribe()
	defer unsub()
	for len(sub.ch) < cap(sub.ch) {
		h.broadcast("filler", []byte(`{}`))
	}
	sub.deliver(broadcastEvent{event: "ocman.queue.updated", data: []byte(`{"sessionID":"s1"}`), key: "precomputed"})
	if _, ok := sub.pending["precomputed"]; !ok || len(sub.pending) != 1 {
		t.Fatalf("pending keys = %v, want [precomputed]", sub.pending)
	}
}

// Merged changes are shared by every subscriber's park: merging for one
// must not leak into another's pending payload.
func TestBroadcastHubMergeDoesNotShareStateAcrossSubscribers(t *testing.T) {
	h := newBroadcastHub()
	a, unsubA := h.subscribe()
	defer unsubA()
	b, unsubB := h.subscribe()
	defer unsubB()
	for len(a.ch) < cap(a.ch) {
		h.broadcast("filler", []byte(`{}`))
	}
	<-b.ch // b keeps one free slot, so its first change is buffered
	h.broadcast("ocman.session.changed", []byte(`{"sessionID":"s1","patch":{"title":"T"}}`))
	h.broadcast("ocman.session.changed", []byte(`{"sessionID":"s1","patch":{"status":"busy"}}`))
	if got := a.drainPending(); len(got) != 1 || string(got[0].data) != `{"patch":{"status":"busy","title":"T"},"sessionID":"s1"}` {
		t.Fatalf("a pending = %+v", got)
	}
	if got := b.drainPending(); len(got) != 1 || string(got[0].data) != `{"sessionID":"s1","patch":{"status":"busy"}}` {
		t.Fatalf("b pending = %+v", got)
	}
}

// A client that stops reading is disconnected by the write deadline and
// unsubscribed, instead of pinning the writer until TCP gives up.
func TestHandleGlobalEventsDropsStalledClient(t *testing.T) {
	old := sseWriteTimeout
	sseWriteTimeout = 50 * time.Millisecond
	t.Cleanup(func() { sseWriteTimeout = old })

	srv := &Server{broadcastHub: newBroadcastHub()}
	// The production middleware chain, so its writer wrappers must pass
	// deadlines and flush errors through.
	ts := httptest.NewServer(withSecurityHeaders(withRequestTiming(withOTel(http.HandlerFunc(srv.handleGlobalEvents)))))
	defer ts.Close()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, ts.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close() // never read: the client is stalled

	big := []byte(`"` + strings.Repeat("x", 1<<20) + `"`)
	deadline := time.Now().Add(10 * time.Second)
	for srv.broadcastHub.subscriberCount() != 0 {
		if time.Now().After(deadline) {
			t.Fatal("stalled client was never unsubscribed")
		}
		srv.broadcastGlobalEvent("big", big)
		time.Sleep(5 * time.Millisecond)
	}
}

func BenchmarkBroadcastSessionChangedFanOut(b *testing.B) {
	h := newBroadcastHub()
	for range 50 {
		_, unsub := h.subscribe()
		b.Cleanup(unsub)
	}
	data := []byte(`{"sessionID":"s1","platform":"opencode","patch":{"status":"busy"}}`)
	for b.Loop() {
		h.broadcast("ocman.session.changed", data)
	}
}

// Concurrent publications reach every subscriber in the same order, both
// through the buffer and when parked: clients apply full snapshots as-is.
func TestBroadcastHubConcurrentPublicationsKeepOneOrder(t *testing.T) {
	for range 200 {
		h := newBroadcastHub()
		a, unsubA := h.subscribe()
		b, unsubB := h.subscribe()
		var wg sync.WaitGroup
		for i := range 24 { // more than the buffer, so the tail parks
			wg.Add(1)
			go func() {
				defer wg.Done()
				h.broadcast("ocman.queue.updated", fmt.Appendf(nil, `{"sessionID":"s1","n":%d}`, i))
			}()
		}
		wg.Wait()
		order := func(sub *broadcastSub) (out []string) {
			for _, ev := range sub.takeBatch() {
				out = append(out, string(ev.data))
			}
			return out
		}
		if ga, gb := order(a), order(b); !slices.Equal(ga, gb) {
			t.Fatalf("subscribers saw different orders:\n%v\n%v", ga, gb)
		}
		unsubA()
		unsubB()
	}
}

type recordingBroadcastWriter struct {
	*httptest.ResponseRecorder
	writes  []string
	flushes int
	failAt  int
	onFlush func(writes []string)
}

func (r *recordingBroadcastWriter) Write(p []byte) (int, error) {
	if r.failAt > 0 && len(r.writes)+1 >= r.failAt {
		return 0, errors.New("write failed")
	}
	r.writes = append(r.writes, string(p))
	return r.ResponseRecorder.Write(p)
}

func (r *recordingBroadcastWriter) Flush() {
	r.flushes++
	r.ResponseRecorder.Flush()
	if r.onFlush != nil {
		r.onFlush(r.writes)
	}
}

func TestHandleGlobalEventsBatchesWakeEventsInSingleFlush(t *testing.T) {
	srv := &Server{broadcastHub: newBroadcastHub()}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	watchdog := time.AfterFunc(2*time.Second, cancel)
	defer watchdog.Stop()

	initialStarted := make(chan struct{})
	releaseInitial := make(chan struct{})
	var once sync.Once
	rec := &recordingBroadcastWriter{
		ResponseRecorder: httptest.NewRecorder(),
		onFlush: func(writes []string) {
			once.Do(func() {
				close(initialStarted)
				<-releaseInitial
			})
			if strings.Contains(writes[len(writes)-1], `"n":19`) {
				cancel()
			}
		},
	}

	done := make(chan struct{})
	go func() {
		defer close(done)
		srv.handleGlobalEvents(rec, httptest.NewRequestWithContext(ctx, http.MethodGet, "/api/events", nil))
	}()
	<-initialStarted

	// While the handler is paused in the initial flush, overflow the 16-slot
	// channel buffer with coalesced events so sub.wake is signaled with both
	// buffered and parked events ready for takeBatch().
	for i := range 20 {
		srv.broadcastGlobalEvent("ocman.queue.updated", fmt.Appendf(nil, `{"sessionID":"s1","n":%d}`, i))
	}
	close(releaseInitial)
	<-done

	var batchWrite string
	for _, w := range rec.writes[1:] {
		if strings.Contains(w, `"n":19`) {
			batchWrite = w
			break
		}
	}
	if batchWrite == "" {
		t.Fatalf("never received final parked event; writes=%d", len(rec.writes))
	}
	if strings.Count(batchWrite, "event: ocman.queue.updated\n") < 2 {
		t.Fatalf("expected multiple wake events in one write, got:\n%s", batchWrite)
	}
}
