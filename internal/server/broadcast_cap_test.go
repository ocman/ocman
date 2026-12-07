package server

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// fillHub registers n plain subscribers and unsubscribes them at cleanup.
func fillHub(t *testing.T, h *broadcastHub, n int) []func() {
	t.Helper()
	unsubs := make([]func(), 0, n)
	for i := 0; i < n; i++ {
		_, unsub := h.subscribe()
		unsubs = append(unsubs, unsub)
	}
	t.Cleanup(func() {
		for _, unsub := range unsubs {
			unsub() // idempotent
		}
	})
	return unsubs
}

// Exactly maxBroadcastSubscribers limited subscriptions are accepted and
// every one after that is rejected; the hub never exceeds the cap.
func TestBroadcastHubCapsLimitedSubscriptions(t *testing.T) {
	h := newBroadcastHub()
	for i := 0; i < maxBroadcastSubscribers; i++ {
		_, unsub, err := h.subscribeLimited()
		if err != nil {
			t.Fatalf("subscription %d rejected before the cap: %v", i, err)
		}
		defer unsub()
	}
	if got := h.subscriberCount(); got != maxBroadcastSubscribers {
		t.Fatalf("subscriberCount = %d, want %d", got, maxBroadcastSubscribers)
	}
	for i := 0; i < 3; i++ {
		sub, unsub, err := h.subscribeLimited()
		if err == nil {
			unsub()
			t.Fatalf("subscription %d past the cap was accepted", i)
		}
		if sub != nil || unsub != nil {
			t.Fatal("a rejected subscription must return no subscriber or unsubscribe func")
		}
		if !strings.Contains(err.Error(), fmt.Sprint(maxBroadcastSubscribers)) {
			t.Fatalf("error %q must name the cap", err)
		}
	}
	if got := h.subscriberCount(); got != maxBroadcastSubscribers {
		t.Fatalf("rejected subscriptions grew the hub: subscriberCount = %d, want %d", got, maxBroadcastSubscribers)
	}
}

// A /api/events client arriving while the hub is at the cap is rejected
// with 503 before any SSE streaming starts, instead of joining — the
// frontend's onerror reconnects with backoff, and live subscribers keep
// their stream.
func TestHandleGlobalEventsRejectsOverCap(t *testing.T) {
	srv := &Server{broadcastHub: newBroadcastHub()}
	fillHub(t, srv.broadcastHub, maxBroadcastSubscribers)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel() // releases the handler if it wrongly subscribed (pre-fix)
	req := httptest.NewRequest(http.MethodGet, "/api/events", nil).WithContext(ctx)

	done := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		rr := httptest.NewRecorder()
		srv.handleGlobalEvents(rr, req)
		done <- rr
	}()
	select {
	case rr := <-done:
		if rr.Code != http.StatusServiceUnavailable {
			t.Fatalf("status = %d, want %d", rr.Code, http.StatusServiceUnavailable)
		}
		if ct := rr.Header().Get("Content-Type"); strings.Contains(ct, "text/event-stream") {
			t.Fatalf("a rejection must not be an SSE stream, Content-Type = %q", ct)
		}
		if rr.Header().Get(headerExpectedRejection) == "" {
			t.Fatal("a capacity rejection must be marked expected so request logging stays quiet")
		}
		if !strings.Contains(rr.Body.String(), fmt.Sprint(maxBroadcastSubscribers)) {
			t.Fatalf("body %q must explain the cap", rr.Body)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("handler accepted a subscription while the hub was at the cap")
	}
}
