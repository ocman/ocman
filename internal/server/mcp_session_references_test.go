package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ocman/ocman/internal/mcpauth"
)

// An agent knows only its native session ID. MCP stores the caller's Ocman
// ID instead and refuses any other native reference.
func TestMCPStoresCallerSessionsByOcmanID(t *testing.T) {
	s, ocman, _, _ := provenanceFixture(t)
	mux := mustRoutes(t, s)
	call := func(tool string, args map[string]any, caller string) string {
		t.Helper()
		body, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": tool, "arguments": args}})
		if err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(string(body)))
		r.RemoteAddr = "127.0.0.1:1"
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Accept", "application/json, text/event-stream")
		if caller != "" {
			r.Header.Set(mcpauth.CallerPlatformHeader, "opencode")
			r.Header.Set(mcpauth.CallerSessionHeader, caller)
		}
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("status %d: %s", w.Code, w.Body.String())
		}
		return w.Body.String()
	}

	if out := call("inbox", map[string]any{"action": "send", "title": "Done", "body": "x", "platform": "opencode", "session_id": "native-caller"}, "native-caller"); strings.Contains(out, `"isError":true`) {
		t.Fatal(out)
	}
	items, err := s.stateDB.ListInboxItems(t.Context())
	if err != nil || len(items) != 1 || items[0].Session == nil || items[0].Session.SessionID != ocman {
		t.Fatalf("inbox stored a native session: %+v %v", items, err)
	}
	for _, caller := range []string{"", "other-native"} {
		out := call("inbox", map[string]any{"action": "send", "title": "Spoof", "body": "x", "platform": "opencode", "session_id": "native-caller"}, caller)
		if !strings.Contains(out, `"isError":true`) || !strings.Contains(out, "must be an Ocman session ID") {
			t.Fatalf("caller %q stored a native reference: %s", caller, out)
		}
	}
	if items, _ := s.stateDB.ListInboxItems(t.Context()); len(items) != 1 {
		t.Fatalf("rejected native reference was stored: %+v", items)
	}
}
