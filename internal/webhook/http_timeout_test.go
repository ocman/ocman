package webhook

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/state"
)

// stalledRelay accepts connections but never answers. An HTTP/1 server only
// notices a gone client between requests, so the handlers block until the
// test releases them right before closing the server.
func stalledRelay(t *testing.T) *httptest.Server {
	t.Helper()
	release := make(chan struct{})
	relay := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-release
	}))
	t.Cleanup(func() { close(release); relay.Close() })
	return relay
}

// bounded runs one request in its own goroutine and fails when it has not
// returned within the budget. Without a client timeout these handlers hang
// until the request context dies, which httptest requests never do.
func bounded(t *testing.T, budget time.Duration, req func() *httptest.ResponseRecorder) *httptest.ResponseRecorder {
	t.Helper()
	done := make(chan *httptest.ResponseRecorder, 1)
	started := time.Now()
	go func() { done <- req() }()
	select {
	case rec := <-done:
		if elapsed := time.Since(started); elapsed > budget {
			t.Fatalf("request took %v, want under %v", elapsed, budget)
		}
		return rec
	case <-time.After(budget):
		t.Fatalf("request did not return within %v", budget)
		return nil
	}
}

func stalledInbox(t *testing.T, m *Module, base, id string) {
	t.Helper()
	if err := m.store.SaveWebhookInbox(t.Context(), state.WebhookInbox{ID: id, RoutineID: id, RelayURL: base, Identity: mustIdentity(t)}); err != nil {
		t.Fatal(err)
	}
}

// A stalled relay (TCP open, no response) must not hang a rotation: the
// bounded client returns an error within the request timeout.
func TestWebhookRotateReturnsWhenRelayStalls(t *testing.T) {
	m, handler := testModule(t)
	m.relayTimeout = 100 * time.Millisecond
	stalledInbox(t, m, stalledRelay(t).URL, "stalled")
	rec := bounded(t, 5*time.Second, func() *httptest.ResponseRecorder {
		return do(t, handler, http.MethodPut, "/api/webhook-inboxes/stalled", `{"reset":true}`)
	})
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("stalled rotate = %d %s, want 500", rec.Code, rec.Body.String())
	}
}

// One stalled rotate must not pin every other inbox forever behind keyMu:
// a healthy inbox still completes, within a bounded wait.
func TestWebhookStalledRotateDoesNotPinOtherInboxes(t *testing.T) {
	m, handler := testModule(t)
	m.relayTimeout = 300 * time.Millisecond
	stalledInbox(t, m, stalledRelay(t).URL, "stalled")
	healthy := fakeInboxRelay(t) // answers rotates for inbox "inbox"
	stalledInbox(t, m, healthy.URL, "inbox")
	stalled := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		stalled <- do(t, handler, http.MethodPut, "/api/webhook-inboxes/stalled", `{"reset":true}`)
	}()
	time.Sleep(50 * time.Millisecond) // let the stalled rotate take keyMu
	rec := bounded(t, 3*time.Second, func() *httptest.ResponseRecorder {
		return do(t, handler, http.MethodPut, "/api/webhook-inboxes/inbox", `{"reset":true}`)
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("healthy rotate = %d %s, want 200", rec.Code, rec.Body.String())
	}
	if rec := <-stalled; rec.Code != http.StatusInternalServerError {
		t.Fatalf("stalled rotate = %d, want 500", rec.Code)
	}
}

// Creating an inbox goes through the same unbounded client; it must fail
// bounded too.
func TestWebhookCreateReturnsWhenRelayStalls(t *testing.T) {
	m, handler := testModule(t)
	m.relayTimeout = 100 * time.Millisecond
	relayURL = stalledRelay(t).URL
	rec := bounded(t, 5*time.Second, func() *httptest.ResponseRecorder {
		return do(t, handler, http.MethodPost, "/api/webhook-inboxes", `{"name":"stalled","enrollmentToken":"enroll"}`)
	})
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("stalled create = %d %s, want 500", rec.Code, rec.Body.String())
	}
}
