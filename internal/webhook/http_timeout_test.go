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
// test releases them right before closing the server. entered receives one
// value per request that reached a handler.
func stalledRelay(t *testing.T) (*httptest.Server, <-chan struct{}) {
	t.Helper()
	release := make(chan struct{})
	entered := make(chan struct{}, 16)
	relay := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case entered <- struct{}{}:
		default:
		}
		<-release
	}))
	t.Cleanup(func() { close(release); relay.Close() })
	return relay, entered
}

// bounded runs one request in its own goroutine and fails when it has not
// returned within the budget. Without a client timeout these handlers hang
// until the request context dies, which httptest requests never do.
func bounded(t *testing.T, budget time.Duration, req func() *httptest.ResponseRecorder) *httptest.ResponseRecorder {
	t.Helper()
	return await(t, budget, start(req))
}

func start(req func() *httptest.ResponseRecorder) <-chan *httptest.ResponseRecorder {
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() { done <- req() }()
	return done
}

func await(t *testing.T, budget time.Duration, done <-chan *httptest.ResponseRecorder) *httptest.ResponseRecorder {
	t.Helper()
	select {
	case rec := <-done:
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

// A stalled relay (TCP open, no response) must not hang any relay-backed
// inbox route: each fails within a bounded time instead.
func TestWebhookRoutesReturnWhenRelayStalls(t *testing.T) {
	for _, tc := range []struct {
		name, method, body string
		want               int
	}{
		{"rotate", http.MethodPut, `{"reset":true}`, http.StatusInternalServerError},
		{"revoke", http.MethodDelete, ``, http.StatusInternalServerError},
		{"secret", http.MethodPatch, `{"secret":"s"}`, http.StatusBadGateway},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, handler := testModule(t)
			m.relayTimeout = 100 * time.Millisecond
			relay, _ := stalledRelay(t)
			stalledInbox(t, m, relay.URL, "stalled")
			rec := bounded(t, 5*time.Second, func() *httptest.ResponseRecorder {
				return do(t, handler, tc.method, "/api/webhook-inboxes/stalled", tc.body)
			})
			if rec.Code != tc.want {
				t.Fatalf("stalled %s = %d %s, want %d", tc.name, rec.Code, rec.Body.String(), tc.want)
			}
		})
	}
}

// One stalled rotate must not pin every other inbox forever behind keyMu:
// a healthy inbox still completes, within a bounded wait.
func TestWebhookStalledRotateDoesNotPinOtherInboxes(t *testing.T) {
	m, handler := testModule(t)
	m.relayTimeout = 300 * time.Millisecond
	relay, entered := stalledRelay(t)
	stalledInbox(t, m, relay.URL, "stalled")
	healthy := fakeInboxRelay(t) // answers rotates for inbox "inbox"
	stalledInbox(t, m, healthy.URL, "inbox")
	stalled := start(func() *httptest.ResponseRecorder {
		return do(t, handler, http.MethodPut, "/api/webhook-inboxes/stalled", `{"reset":true}`)
	})
	// The stalled rotate reached the relay, so it holds keyMu now.
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("stalled rotate never reached the relay")
	}
	rec := bounded(t, 3*time.Second, func() *httptest.ResponseRecorder {
		return do(t, handler, http.MethodPut, "/api/webhook-inboxes/inbox", `{"reset":true}`)
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("healthy rotate = %d %s, want 200", rec.Code, rec.Body.String())
	}
	if rec := await(t, 3*time.Second, stalled); rec.Code != http.StatusInternalServerError {
		t.Fatalf("stalled rotate = %d, want 500", rec.Code)
	}
}

// Creating an inbox goes through the same unbounded client; it must fail
// bounded too.
func TestWebhookCreateReturnsWhenRelayStalls(t *testing.T) {
	m, handler := testModule(t)
	m.relayTimeout = 100 * time.Millisecond
	relay, _ := stalledRelay(t)
	relayURL = relay.URL
	rec := bounded(t, 5*time.Second, func() *httptest.ResponseRecorder {
		return do(t, handler, http.MethodPost, "/api/webhook-inboxes", `{"name":"stalled","enrollmentToken":"enroll"}`)
	})
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("stalled create = %d %s, want 500", rec.Code, rec.Body.String())
	}
}
