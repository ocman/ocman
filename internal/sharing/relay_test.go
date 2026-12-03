package sharing

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ocman/ocman/internal/state"
)

func TestShareLinkViewUsesRelayURL(t *testing.T) {
	m := &Module{}
	link := state.ShareLink{Token: "local-token", RelayURL: "https://relay.example.com", RelayID: "20260813-abc", RelayKey: "secret-key"}
	view := m.shareLinkView(httptest.NewRequest(http.MethodGet, "http://localhost:8228/api/session/s/share", nil), link)
	if view.URL != "https://relay.example.com/v/20260813-abc#k=secret-key" {
		t.Fatalf("url = %q", view.URL)
	}
}
