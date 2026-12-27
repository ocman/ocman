package providersupervisor

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/providerprotocol"
)

// A healthy stream that finishes flushing the acknowledged frame while ACK
// pruning at the retention cap inspects its lease keeps that lease: the
// pruner must not combine a pre-flush cursor with the post-flush clear of
// the in-flight marker and evict a caught-up consumer.
func TestCapPruneKeepsLeaseFlushingAcknowledgedFrame(t *testing.T) {
	s := supervisor(t)
	oldLimit, oldHook := retainLimit, evictProgressTestHook
	t.Cleanup(func() { retainLimit, evictProgressTestHook = oldLimit, oldHook })
	retainLimit = 2
	publish(t, s, "message.part.updated", `{"part":{"sessionID":"a","id":"open"}}`)
	snapshot := takeSnapshot(t, s, "a")
	publish(t, s, "session.status", `{"sessionID":"a","status":{"type":"busy"}}`)
	publish(t, s, "message.part.updated", `{"part":{"sessionID":"a","id":"p"}}`)
	publish(t, s, "session.idle", `{"sessionID":"a"}`)
	idle := s.seq

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	w := &steppedWriter{header: http.Header{}, writing: make(chan []byte), release: make(chan struct{}), stop: ctx.Done()}
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.ServeHTTP(w, httptest.NewRequest(http.MethodGet, fmt.Sprintf("/events?after=%d&lease=%s", snapshot.Cursor, snapshot.Lease), nil).WithContext(ctx))
	}()
	// Stop and join the handler before fixture cleanup restores retainLimit.
	defer func() {
		cancel()
		<-done
	}()
	// release lets the pending write finish; false means the request ended.
	release := func() bool {
		select {
		case w.release <- struct{}{}:
			return true
		case <-ctx.Done():
			return false
		}
	}
	frame := func() []byte {
		t.Helper()
		select {
		case b := <-w.writing:
			return b
		case <-time.After(3 * time.Second):
			t.Fatal("stream wrote no frame")
			return nil
		}
	}
	for range 2 { // busy and part flush normally
		frame()
		if !release() {
			t.Fatal("stream ended before its frame was released")
		}
	}
	if b := frame(); !bytes.Contains(b, fmt.Appendf(nil, "id: %d\n", idle)) {
		t.Fatalf("third frame %q, want the idle event", b)
	}
	// The idle frame is mid-write. The pruner completes that flush between
	// its two progress reads; the writer then waits for s.mu to record it.
	var once sync.Once
	evictProgressTestHook = func() {
		once.Do(func() {
			if !release() {
				t.Error("stream ended before the idle frame was released")
				return
			}
			deadline := time.Now().Add(3 * time.Second)
			for s.leases[snapshot.Lease].inFlight.Load() != 0 { // s.mu is held by the pruner
				if time.Now().After(deadline) {
					t.Error("writer never finished the flush")
					return
				}
				time.Sleep(time.Millisecond)
			}
		})
	}
	if rec := request(s, "POST", "/sessions/a/ack", fmt.Sprintf(`{"sequence":%d}`, idle)); rec.Code != http.StatusNoContent {
		t.Fatal(rec.Code, rec.Body.String())
	}
	evictProgressTestHook = func() {}
	s.mu.Lock()
	_, leased := s.leases[snapshot.Lease]
	evicted := s.evicted[snapshot.Lease]
	s.mu.Unlock()
	if !leased || evicted {
		t.Fatalf("caught-up stream was evicted (leased=%v evicted=%v)", leased, evicted)
	}
	publish(t, s, "session.status", `{"sessionID":"a","status":{"type":"busy"}}`)
	if b := frame(); !bytes.Contains(b, fmt.Appendf(nil, "id: %d\n", s.seq)) {
		t.Fatalf("next frame %q, want sequence %d", b, s.seq)
	}
	if !release() {
		t.Fatal("stream ended before the next frame was released")
	}
}

// Hold the stream on a frame while both a sequenced event and a live notice
// become ready. Neither select order may deliver the notice first.
func TestNoticeFollowsCommittedBusy(t *testing.T) {
	s := supervisor(t)
	snapshot := takeSnapshot(t, s, "a")
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	w := &steppedWriter{header: http.Header{}, writing: make(chan []byte), release: make(chan struct{}), stop: ctx.Done()}
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.ServeHTTP(w, httptest.NewRequest(http.MethodGet, fmt.Sprintf("/events?notices=1&after=%d&lease=%s", snapshot.Cursor, snapshot.Lease), nil).WithContext(ctx))
	}()
	defer func() { cancel(); <-done }()
	frame := func(want string) {
		t.Helper()
		select {
		case data := <-w.writing:
			if !bytes.Contains(data, []byte(want)) {
				t.Fatalf("want %s, got %s", want, data)
			}
		case <-done:
			t.Fatalf("stream ended before %s", want)
		}
	}
	for range 20 {
		publish(t, s, "message.part.updated", `{"part":{"sessionID":"a","id":"p"}}`)
		frame("message.part.updated")
		publish(t, s, "session.status", `{"sessionID":"a","status":{"type":"busy"}}`)
		s.PublishNotice(providerprotocol.SessionNotice{SessionID: "a", Title: "notice"})
		w.release <- struct{}{}
		frame("session.status")
		w.release <- struct{}{}
		frame(providerprotocol.EventSessionNotice)
		w.release <- struct{}{}
	}
}

// steppedWriter is an SSE client that releases each event write on demand.
// Closing stop fails any pending write, so a failed assertion cannot leave the
// SSE handler blocked in Write.
type steppedWriter struct {
	header  http.Header
	writing chan []byte
	release chan struct{}
	stop    <-chan struct{}
}

func (w *steppedWriter) Header() http.Header { return w.header }
func (w *steppedWriter) WriteHeader(int)     {}
func (w *steppedWriter) Flush()              {}
func (w *steppedWriter) Write(b []byte) (int, error) {
	if bytes.HasPrefix(b, []byte(": ")) {
		return len(b), nil
	}
	select {
	case w.writing <- append([]byte(nil), b...):
	case <-w.stop:
		return 0, context.Canceled
	}
	select {
	case <-w.release:
		return len(b), nil
	case <-w.stop:
		return 0, context.Canceled
	}
}
