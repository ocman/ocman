package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ocman/ocman/internal/mcpauth"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/platforms/owned"
	"github.com/ocman/ocman/internal/sessioncatalog"
	"github.com/ocman/ocman/internal/statev2/statev2test"
)

type rulesNative struct{ *fakePlatform }

func (*rulesNative) HistoryIdentity(context.Context) (platforms.HistoryIdentity, error) {
	return platforms.HistoryIdentity{Platform: "claudecode", SourceKey: "source"}, nil
}

// rulesFixture serves MCP with one catalogued session, "native-caller", whose
// adapter is native.
func rulesFixture(t *testing.T, native *fakePlatform) func(method, tool, caller string) string {
	t.Helper()
	s, reg := newSessionsTestServer(t)
	store, err := sessioncatalog.New(s.stateDB)
	if err != nil {
		t.Fatal(err)
	}
	source := sessioncatalog.Source{OwnerID: "owner", Platform: "claudecode", SourceKey: "source"}
	if _, err := store.Reconcile(t.Context(), source, []sessioncatalog.NativeSession{{ID: "native-caller", Directory: "/project"}}); err != nil {
		t.Fatal(err)
	}
	native.PlatformID = "claudecode"
	adapter, err := owned.New(t.Context(), &rulesNative{native}, store, statev2test.Open(t), "owner")
	if err != nil {
		t.Fatal(err)
	}
	if err := reg.RegisterConnection("cnx_caller", adapter); err != nil {
		t.Fatal(err)
	}
	reg.SetSourceResolver(func(context.Context, string, string, string) (platforms.ID, error) { return "cnx_caller", nil })
	s.sessions.WithSessionCatalogue(store, "owner")
	s.historyOwner = "owner"
	mux := mustRoutes(t, s)
	return func(method, tool, caller string) string {
		t.Helper()
		params := map[string]any{}
		if tool != "" {
			params = map[string]any{"name": tool, "arguments": map[string]any{"action": "help"}}
		}
		body, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
		if err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(string(body)))
		r.RemoteAddr = "127.0.0.1:1"
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Accept", "application/json, text/event-stream")
		if caller != "" {
			r.Header.Set(mcpauth.CallerPlatformHeader, "claudecode")
			r.Header.Set(mcpauth.CallerSessionHeader, caller)
		}
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("status %d: %s", w.Code, w.Body.String())
		}
		return w.Body.String()
	}
}

func TestMCPWithholdsToolsTheCallersRulesDeny(t *testing.T) {
	const denied, unread = "permission rules deny the inbox tool", "permission rules could not be read"
	deny := []platforms.PermissionRule{{Permission: "mcp__ocman__inbox", Pattern: "*", Action: "deny"}}
	owns := platforms.Capabilities{PermissionRules: true, ExactPatterns: true}
	for name, tc := range map[string]struct {
		caps   platforms.Capabilities
		rules  []platforms.PermissionRule
		err    error
		caller string
		listed bool
		want   string // of calling inbox; empty when it works
	}{
		"denied":                 {caps: owns, rules: deny, caller: "native-caller", want: denied},
		"no rules":               {caps: owns, caller: "native-caller", listed: true},
		"unreadable":             {caps: owns, err: errors.New("boom"), caller: "native-caller", listed: true, want: unread},
		"unnamed client":         {caps: owns, rules: deny, listed: true},
		"unknown session":        {caps: owns, rules: deny, caller: "other", listed: true},
		"platform enforces them": {caps: platforms.Capabilities{PermissionRules: true}, rules: deny, caller: "native-caller", listed: true},
	} {
		t.Run(name, func(t *testing.T) {
			request := rulesFixture(t, &fakePlatform{Caps: tc.caps, PermissionRulesFn: func(id string) ([]platforms.PermissionRule, error) {
				if id != "native-caller" {
					t.Errorf("rules of %q", id)
				}
				return tc.rules, tc.err
			}})
			list := request("tools/list", "", tc.caller)
			if strings.Contains(list, `"name":"inbox"`) != tc.listed || !strings.Contains(list, `"name":"sessions"`) {
				t.Errorf("list: %s", list)
			}
			out := request("tools/call", "inbox", tc.caller)
			if failed := strings.Contains(out, `"isError":true`); failed != (tc.want != "") || !strings.Contains(out, tc.want) {
				t.Errorf("inbox: %s", out)
			}
			if tc.err == nil {
				if out := request("tools/call", "sessions", tc.caller); strings.Contains(out, `"isError":true`) {
					t.Errorf("sessions: %s", out)
				}
			}
		})
	}
}
