package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ocman/ocman/internal/sessioncatalog"
	"github.com/ocman/ocman/internal/statev2"
)

func TestSessionContentSearchRoute(t *testing.T) {
	srv := testServer(t)
	request := func(handler http.Handler, method, body string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, "/api/sessions/search", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		return w
	}
	mux := mustRoutes(t, srv)
	srv.historyAnalytics = nil
	if w := request(mux, http.MethodPost, `{"query":"need le"}`); w.Code != http.StatusServiceUnavailable {
		t.Fatalf("missing history: %d %s", w.Code, w.Body)
	}
	history := storedProjectFixture(t, srv)
	if _, err := history.Commit(t.Context(), statev2.Batch{
		Session:  statev2.Session{Key: statev2.Key{InstanceID: "fixture", SessionID: "ocm_older"}, Title: "Older work", Directory: "/repo", UpdatedAt: 1},
		Messages: []statev2.Message{{ID: "m", Role: "assistant", ConversationVisible: true}},
		Parts:    []statev2.Part{{ID: "p", MessageID: "m", Kind: "text", Text: "An old Needle phrase"}},
	}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		method, body string
		want         int
	}{
		{http.MethodPost, `{"query":" needle "}`, http.StatusOK},
		{http.MethodPost, `{"query":" "}`, http.StatusBadRequest},
		{http.MethodPost, `{"query":"` + strings.Repeat("a", 1025) + `"}`, http.StatusBadRequest},
		{http.MethodPost, `{`, http.StatusBadRequest},
		{http.MethodGet, "", http.StatusMethodNotAllowed},
	} {
		w := request(mux, tc.method, tc.body)
		if w.Code != tc.want {
			t.Fatalf("%s: got %d want %d: %s", tc.method, w.Code, tc.want, w.Body)
		}
		if w.Code == http.StatusOK {
			var result struct {
				Matches  []statev2.SessionTextMatch
				Indexing bool
			}
			if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || result.Indexing || len(result.Matches) != 1 || result.Matches[0].ID != "ocm_older" || result.Matches[0].Snippet != "An old Needle phrase" || w.Header().Get("Cache-Control") != "no-store" {
				t.Fatalf("unexpected search results: %s (%v)", w.Body, err)
			}
		}
	}
	srv.auth = newTestAuth(t, "password")
	if w := request(mux, http.MethodPost, `{"query":"needle"}`); w.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated search: %d %s", w.Code, w.Body)
	}
}

func TestSessionContentSearchPluginOptIn(t *testing.T) {
	srv := testServer(t)
	history := storedProjectFixture(t, srv)
	catalogue, err := sessioncatalog.New(srv.stateDB)
	if err != nil {
		t.Fatal(err)
	}
	plugin, _, err := catalogue.Reserve(t.Context(), sessioncatalog.Reservation{
		OwnerID: "fixture", Platform: "test", Directory: "/repo", RequestKey: "plugin-run", Origin: sessioncatalog.Plugin, OriginID: "sample", PayloadHash: strings.Repeat("a", 64),
	})
	if err != nil {
		t.Fatal(err)
	}
	const binding = "ocm_00000000-0000-4000-8000-000000000022"
	if _, err := srv.stateDB.SQL().Exec(`INSERT INTO session_segment(root,seq,binding,platform,start_count,end_count) VALUES(?,0,?,'old',0,1),(?,1,?,'test',0,NULL)`, plugin.ID, plugin.ID, plugin.ID, binding); err != nil {
		t.Fatal(err)
	}
	ids := []string{"ocm_regular", plugin.ID, binding}
	for i, id := range ids {
		if _, err := history.Commit(t.Context(), statev2.Batch{
			Session:  statev2.Session{Key: statev2.Key{InstanceID: "fixture", SessionID: id}, Title: "Earlier work", Directory: "/repo", UpdatedAt: int64(i + 1)},
			Messages: []statev2.Message{{ID: "m", Role: "assistant", ConversationVisible: true}},
			Parts:    []statev2.Part{{ID: "p", MessageID: "m", Kind: "text", Text: "needle"}},
		}); err != nil {
			t.Fatal(err)
		}
	}
	mux := mustRoutes(t, srv)
	for _, tc := range []struct {
		name, body string
		want       []string
	}{
		{"default", `{"query":"needle"}`, ids[:1]},
		{"opt in", `{"query":"needle","includePluginSessions":true}`, []string{binding, plugin.ID, ids[0]}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/api/sessions/search", strings.NewReader(tc.body))
			req.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, req)
			var result struct{ Matches []statev2.SessionTextMatch }
			if err := json.Unmarshal(w.Body.Bytes(), &result); w.Code != http.StatusOK || err != nil || len(result.Matches) != len(tc.want) {
				t.Fatalf("expected matches %v, got %d %s (%v)", tc.want, w.Code, w.Body, err)
			}
			for i, match := range result.Matches {
				if match.ID != tc.want[i] {
					t.Fatalf("match %d: got %q want %q", i, match.ID, tc.want[i])
				}
			}
		})
	}
}
