package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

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

func TestSessionContentSearchDirectoryScopeAndVisibilityFilters(t *testing.T) {
	srv := testServer(t)
	history := storedProjectFixture(t, srv)
	catalogue, err := sessioncatalog.New(srv.stateDB)
	if err != nil {
		t.Fatal(err)
	}
	commit := func(id, dir string, createdAt, updatedAt int64) {
		t.Helper()
		if _, err := history.Commit(t.Context(), statev2.Batch{
			Session:  statev2.Session{Key: statev2.Key{InstanceID: "fixture", SessionID: id}, Title: id, Directory: dir, CreatedAt: createdAt, UpdatedAt: updatedAt},
			Messages: []statev2.Message{{ID: "m", Role: "assistant", ConversationVisible: true}},
			Parts:    []statev2.Part{{ID: "p", MessageID: "m", Kind: "text", Text: "unique needle phrase"}},
		}); err != nil {
			t.Fatal(err)
		}
	}

	// 21 newer out-of-scope sessions must not crowd out an older in-scope session.
	commit("ocm_target", "/repo/sub", 42, 100)
	for i := range 21 {
		commit(fmt.Sprintf("ocm_other_%02d", i), "/other", 200+int64(i), 200+int64(i))
	}
	commit("ocm_archived", "/repo", 50, 110)
	if err := srv.stateDB.ArchiveSession(t.Context(), "test", "ocm_archived", 110); err != nil {
		t.Fatal(err)
	}
	commit("ocm_snoozed", "/repo", 60, 120)
	if err := srv.stateDB.SnoozeSession(t.Context(), "test", "ocm_snoozed", time.Now().Add(time.Hour).UnixMilli()); err != nil {
		t.Fatal(err)
	}
	factory, _, err := catalogue.Reserve(t.Context(), sessioncatalog.Reservation{
		OwnerID: "fixture", Platform: "test", Directory: "/repo", RequestKey: "factory-1", Origin: sessioncatalog.Factory, OriginID: "f1", PayloadHash: strings.Repeat("b", 64),
	})
	if err != nil {
		t.Fatal(err)
	}
	commit(factory.ID, "/repo", 70, 130)
	routine, _, err := catalogue.Reserve(t.Context(), sessioncatalog.Reservation{
		OwnerID: "fixture", Platform: "test", Directory: "/repo", RequestKey: "routine-1", Origin: sessioncatalog.Routine, OriginID: "r1", PayloadHash: strings.Repeat("c", 64),
	})
	if err != nil {
		t.Fatal(err)
	}
	commit(routine.ID, "/repo", 80, 140)
	child, _, err := catalogue.Reserve(t.Context(), sessioncatalog.Reservation{
		OwnerID: "fixture", Platform: "test", Directory: "/repo", ParentID: factory.ID, RequestKey: "child-1", Origin: sessioncatalog.User, PayloadHash: strings.Repeat("d", 64),
	})
	if err != nil {
		t.Fatal(err)
	}
	commit(child.ID, "/repo", 90, 150)

	mux := mustRoutes(t, srv)
	search := func(body string) []statev2.SessionTextMatch {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/api/sessions/search", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("status %d: %s", w.Code, w.Body)
		}
		var result struct{ Matches []statev2.SessionTextMatch }
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		return result.Matches
	}

	// Scoped search with all exclusions returns only ocm_target with its real CreatedAt.
	got := search(`{"query":"needle","directory":"/repo","excludeArchived":true,"excludeSnoozed":true,"excludeFactory":true,"excludeRoutines":true,"excludeChildren":true}`)
	if len(got) != 1 || got[0].ID != "ocm_target" || got[0].CreatedAt != 42 || got[0].UpdatedAt != 100 {
		t.Fatalf("expected only ocm_target (createdAt=42), got %+v", got)
	}

	// Including snoozed while excluding archived keeps ocm_snoozed without leaking ocm_archived.
	withSnoozed := search(`{"query":"needle","directory":"/repo","excludeArchived":true,"excludeSnoozed":false,"excludeFactory":true,"excludeRoutines":true,"excludeChildren":true}`)
	if len(withSnoozed) != 2 || withSnoozed[0].ID != "ocm_snoozed" || withSnoozed[1].ID != "ocm_target" {
		t.Fatalf("expected snoozed + target, got %+v", withSnoozed)
	}
}
