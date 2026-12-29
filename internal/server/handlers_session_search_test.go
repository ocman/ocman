package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/sessioncatalog"
	"github.com/ocman/ocman/internal/state"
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

	// 21 newer out-of-scope sessions must not crowd out an older in-scope session
	// or a managed worktree belonging to /src/repo.
	commit("ocm_target", "/src/repo/sub", 42, 100)
	commit("ocm_worktree", "/src/.worktrees/repo/wt-1", 43, 105)
	for i := range 21 {
		commit(fmt.Sprintf("ocm_other_%02d", i), "/other", 200+int64(i), 200+int64(i))
	}
	commit("ocm_archived", "/src/repo", 50, 110)
	if err := srv.stateDB.ArchiveSession(t.Context(), "test", "ocm_archived", 110); err != nil {
		t.Fatal(err)
	}
	commit("ocm_proj_archived", "/src/archived-proj", 55, 115)
	if err := srv.stateDB.ArchiveProject(t.Context(), "local", "/src/archived-proj"); err != nil {
		t.Fatal(err)
	}
	commit("ocm_snoozed", "/src/repo", 60, 120)
	if err := srv.stateDB.SnoozeSession(t.Context(), "test", "ocm_snoozed", time.Now().Add(time.Hour).UnixMilli()); err != nil {
		t.Fatal(err)
	}
	factory, _, err := catalogue.Reserve(t.Context(), sessioncatalog.Reservation{
		OwnerID: "fixture", Platform: "test", Directory: "/src/repo", RequestKey: "factory-1", Origin: sessioncatalog.Factory, OriginID: "f1", PayloadHash: strings.Repeat("b", 64),
	})
	if err != nil {
		t.Fatal(err)
	}
	commit(factory.ID, "/src/repo", 70, 130)
	routine, _, err := catalogue.Reserve(t.Context(), sessioncatalog.Reservation{
		OwnerID: "fixture", Platform: "test", Directory: "/src/repo", RequestKey: "routine-1", Origin: sessioncatalog.Routine, OriginID: "r1", PayloadHash: strings.Repeat("c", 64),
	})
	if err != nil {
		t.Fatal(err)
	}
	commit(routine.ID, "/src/repo", 80, 140)
	child, _, err := catalogue.Reserve(t.Context(), sessioncatalog.Reservation{
		OwnerID: "fixture", Platform: "test", Directory: "/src/repo", ParentID: factory.ID, RequestKey: "child-1", Origin: sessioncatalog.User, PayloadHash: strings.Repeat("d", 64),
	})
	if err != nil {
		t.Fatal(err)
	}
	commit(child.ID, "/src/repo", 90, 150)

	// Creator-linked descendant of a routine run must inherit routine visibility and count as a child.
	commit("ocm_routine_child", "/src/repo", 92, 155)
	if err := srv.stateDB.RecordSessionCreator(t.Context(), state.SessionCreator{
		Platform: "test", SessionID: "ocm_routine_child",
		CreatorPlatform: "test", CreatorSessionID: routine.ID, CreatedAt: 92,
	}); err != nil {
		t.Fatal(err)
	}

	// User session launched by a plugin stays visible as a top-level row.
	commit("ocm_plugin_launched", "/src/repo", 94, 160)
	if err := srv.stateDB.RecordSessionCreator(t.Context(), state.SessionCreator{
		Platform: "test", SessionID: "ocm_plugin_launched",
		CreatorPlatform: "test", CreatorSessionID: "ocm_plugin_parent", CreatorOrigin: string(sessioncatalog.Plugin), CreatedAt: 94,
	}); err != nil {
		t.Fatal(err)
	}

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

	// Scoped search includes /src/repo/sub, managed worktree /src/.worktrees/repo/wt-1,
	// and plugin-launched top-level session, while excluding archived, snoozed, factory,
	// routine, native child, and creator-linked routine descendant.
	got := search(`{"query":"needle","directory":"/src/repo","excludeArchived":true,"excludeSnoozed":true,"excludeFactory":true,"excludeRoutines":true,"excludeChildren":true}`)
	if len(got) != 3 || got[0].ID != "ocm_plugin_launched" || got[1].ID != "ocm_worktree" || got[2].ID != "ocm_target" || got[2].CreatedAt != 42 {
		t.Fatalf("expected [ocm_plugin_launched ocm_worktree ocm_target], got %+v", got)
	}

	// Including children still hides creator-linked routine descendant when excludeRoutines is true.
	withChildren := search(`{"query":"needle","directory":"/src/repo","excludeArchived":true,"excludeSnoozed":true,"excludeFactory":true,"excludeRoutines":true,"excludeChildren":false}`)
	for _, m := range withChildren {
		if m.ID == "ocm_routine_child" {
			t.Fatalf("creator-linked routine descendant leaked when excludeRoutines=true: %+v", withChildren)
		}
	}

	// Including snoozed while excluding archived keeps ocm_snoozed without leaking ocm_archived.
	withSnoozed := search(`{"query":"needle","directory":"/src/repo","excludeArchived":true,"excludeSnoozed":false,"excludeFactory":true,"excludeRoutines":true,"excludeChildren":true}`)
	if len(withSnoozed) != 4 || withSnoozed[1].ID != "ocm_snoozed" {
		t.Fatalf("expected ocm_snoozed included without ocm_archived, got %+v", withSnoozed)
	}

	// Effective project archive state excludes sessions in an archived project.
	projArchived := search(`{"query":"needle","directory":"/src/archived-proj","excludeArchived":true}`)
	if len(projArchived) != 0 {
		t.Fatalf("expected archived project session to be excluded, got %+v", projArchived)
	}

	// Archived session with newer background work stays excluded under default halt-mode policy.
	bgSession := db.Session{
		ID:                  "ocm_bg_archived",
		Platform:            "test",
		Title:               "ocm_bg_archived",
		Directory:           "/src/bg-proj",
		Status:              db.StatusDone,
		TimeCreated:         100,
		TimeUpdated:         150,
		BackgroundTaskCount: 1,
	}
	fake := &fakePlatform{
		PlatformID:  "test",
		SessionList: []db.Session{bgSession},
		SessionFn: func(id string) (*platforms.SessionDetail, error) {
			if id == bgSession.ID {
				copy := bgSession
				return &platforms.SessionDetail{Session: &copy}, nil
			}
			return nil, platforms.ErrNotFound
		},
	}
	srv.registry.Register(fake)
	commit("ocm_bg_archived", "/src/bg-proj", 100, 150)
	if err := srv.stateDB.ArchiveSession(t.Context(), "test", "ocm_bg_archived", 120); err != nil {
		t.Fatal(err)
	}
	bgArchived := search(`{"query":"needle","directory":"/src/bg-proj","excludeArchived":true}`)
	if len(bgArchived) != 0 {
		t.Fatalf("expected archived session with unfinished background work to stay excluded, got %+v", bgArchived)
	}
}
