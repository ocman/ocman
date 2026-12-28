package sharing

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ocman/ocman/internal/state"
	"github.com/ocman/ocman/internal/state/statetest"
)

// The delete token is only reachable through the active link, so a share whose
// relay copy is still up must stay listed for another try.
func TestRevokeKeepsTheLinkUntilTheRelayCopyIsGone(t *testing.T) {
	status := http.StatusInternalServerError
	relay := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodDelete || r.URL.Path != "/s/relay-1" || r.Header.Get("Authorization") != "Bearer delete-me" {
			t.Errorf("relay request = %s %s %q", r.Method, r.URL.Path, r.Header.Get("Authorization"))
		}
		w.WriteHeader(status)
	}))
	defer relay.Close()
	store, err := state.Open(statetest.Path(t))
	if err != nil {
		t.Fatal(err)
	}
	link, err := store.CreateShareLink(t.Context(), "opencode", "s", 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetShareRelay(t.Context(), link.Token, state.ShareRelay{URL: relay.URL, ID: "relay-1", Key: "key", DeleteToken: "delete-me"}); err != nil {
		t.Fatal(err)
	}
	m := NewModule(Deps{Store: store})
	revoke := func(session string) int {
		r := httptest.NewRequest(http.MethodDelete, "/", nil)
		r.SetPathValue("token", link.Token)
		rec := httptest.NewRecorder()
		m.handleRevokeSessionShare(rec, r, session, blockingSessionAdapter{})
		return rec.Code
	}
	active := func() bool {
		_, ok, err := store.GetActiveShareLink(t.Context(), link.Token)
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}
	if code := revoke("another-session"); code != http.StatusNotFound || !active() {
		t.Fatalf("revoke through another session = %d, active %v", code, active())
	}
	if code := revoke("s"); code != http.StatusServiceUnavailable || !active() {
		t.Fatalf("failed relay delete = %d, active %v; want 503 and a retryable link", code, active())
	}
	status = http.StatusNoContent
	if code := revoke("s"); code != http.StatusNoContent || active() {
		t.Fatalf("retry = %d, active %v", code, active())
	}
	_ = store.Close()
	if code := revoke("s"); code != http.StatusInternalServerError {
		t.Fatalf("closed store = %d", code)
	}
}
