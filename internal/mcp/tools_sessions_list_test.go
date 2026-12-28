package mcp_test

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/testutil"
)

func listIDs(t *testing.T, text string) []string {
	t.Helper()
	var rows []map[string]any
	if err := json.Unmarshal([]byte(text), &rows); err != nil {
		t.Fatalf("list output %q: %v", text, err)
	}
	ids := make([]string, 0, len(rows))
	for _, row := range rows {
		ids = append(ids, row["id"].(string))
	}
	return ids
}

func TestSessionListFiltersByAgeAndOrigin(t *testing.T) {
	now := time.Now().UnixMilli()
	day := int64(24 * time.Hour / time.Millisecond)
	svc := &fakeSessionService{sessions: []db.Session{
		{ID: "user-new", Platform: "opencode", TimeUpdated: now},
		{ID: "plugin-new", Platform: "opencode", TimeUpdated: now, Origin: "plugin"},
		{ID: "routine-new", Platform: "opencode", TimeUpdated: now - day/2, RoutineID: "rtn_1"},
		{ID: "factory-new", Platform: "opencode", TimeUpdated: now - day/2, FactoryAttemptID: "att_1"},
		{ID: "user-old", Platform: "opencode", TimeUpdated: now - 3*day, Origin: "user"},
	}}
	srv := sessionServer(t, svc)
	for _, test := range []struct {
		name string
		args map[string]any
		want []string
	}{
		// Plugin sessions are hidden unless origin names them explicitly.
		{"all", map[string]any{}, []string{"user-new", "routine-new", "factory-new", "user-old"}},
		{"since", map[string]any{"since_days": 1}, []string{"user-new", "routine-new", "factory-new"}},
		{"exclude automation", map[string]any{"exclude_origin": "plugin,routine"}, []string{"user-new", "factory-new", "user-old"}},
		{"select plugin", map[string]any{"origin": "plugin"}, []string{"plugin-new"}},
		{"select user and plugin", map[string]any{"origin": "user,plugin", "since_days": 1}, []string{"user-new", "plugin-new"}},
		{"select user", map[string]any{"origin": "user", "since_days": 2}, []string{"user-new"}},
		{"select routine", map[string]any{"origin": "routine, "}, []string{"routine-new"}},
		// Filters apply before the limit so automation cannot crowd out matches.
		{"limit after filter", map[string]any{"exclude_origin": "plugin", "limit": 2}, []string{"user-new", "routine-new"}},
		{"no match", map[string]any{"origin": "external"}, []string{}},
	} {
		t.Run(test.name, func(t *testing.T) {
			test.args["action"] = "list"
			result := testutil.CallTool(t, srv, "sessions", test.args)
			if result.IsError {
				t.Fatalf("list: %s", testutil.ResultText(result))
			}
			got := listIDs(t, testutil.ResultText(result))
			if len(got) != len(test.want) {
				t.Fatalf("ids = %v, want %v", got, test.want)
			}
			for i := range got {
				if got[i] != test.want[i] {
					t.Fatalf("ids = %v, want %v", got, test.want)
				}
			}
		})
	}
	for _, args := range []map[string]any{
		{"since_days": 0}, {"since_days": 366}, {"origin": "robot"}, {"exclude_origin": "user,robot"}, {"origin": 1}, {"detail": "yes"},
	} {
		args["action"] = "list"
		if result := testutil.CallTool(t, srv, "sessions", args); !result.IsError {
			t.Fatalf("args %v accepted: %s", args, testutil.ResultText(result))
		}
	}
}

func TestSessionListIsCompactByDefault(t *testing.T) {
	svc := &fakeSessionService{sessions: []db.Session{{ID: "ses_1", Platform: "opencode", Title: "Fix", Directory: "/repo", Branch: "fix", Status: db.StatusDone, Origin: "routine", RoutineID: "rtn_1", TimeCreated: 1, TimeUpdated: 2, TotalCost: 1.5, MessageCount: 9, RemoteID: "local"}}}
	srv := sessionServer(t, svc)
	var compact []map[string]any
	if err := json.Unmarshal([]byte(testutil.ResultText(testutil.CallTool(t, srv, "sessions", map[string]any{"action": "list"}))), &compact); err != nil || len(compact) != 1 {
		t.Fatalf("compact: %v %v", compact, err)
	}
	for _, key := range []string{"id", "platform", "title", "directory", "branch", "status", "origin", "routineId", "timeCreated", "timeUpdated", "archived"} {
		if _, ok := compact[0][key]; !ok {
			t.Errorf("compact row lacks %s: %v", key, compact[0])
		}
	}
	for _, key := range []string{"totalCost", "messageCount", "summaryFiles", "seenTimeUpdated"} {
		if _, ok := compact[0][key]; ok {
			t.Errorf("compact row includes %s: %v", key, compact[0])
		}
	}
	var full []map[string]any
	if err := json.Unmarshal([]byte(testutil.ResultText(testutil.CallTool(t, srv, "sessions", map[string]any{"action": "list", "detail": true}))), &full); err != nil || len(full) != 1 || full[0]["totalCost"] != 1.5 {
		t.Fatalf("detail: %v %v", full, err)
	}
}

func TestSessionSearchExcludesPluginByDefault(t *testing.T) {
	now := time.Now().UnixMilli()
	svc := &fakeSessionService{
		sessions: []db.Session{
			{ID: "user-build", Platform: "opencode", Title: "build", TimeUpdated: now},
			{ID: "plugin-build", Platform: "opencode", Title: "build", TimeUpdated: now, Origin: "plugin"},
		},
		matches: []db.TextMatch{
			{Platform: "opencode", SessionID: "user-build", PartID: "p1", MessageID: "m1", Role: "user", Snippet: "weave-cli"},
			{Platform: "opencode", SessionID: "plugin-build", PartID: "p2", MessageID: "m2", Role: "assistant", Snippet: "weave-cli"},
		},
	}
	srv := sessionServer(t, svc)
	for _, test := range []struct {
		name string
		args map[string]any
		want []string
	}{
		{"metadata default", map[string]any{"query": "build"}, []string{"user-build"}},
		{"metadata opt in", map[string]any{"query": "build", "origin": "plugin"}, []string{"plugin-build"}},
		{"metadata keeps exclude", map[string]any{"query": "build", "exclude_origin": "routine"}, []string{"user-build"}},
		{"content default", map[string]any{"query": "weave-cli", "content": true}, []string{"user-build"}},
		{"content opt in", map[string]any{"query": "weave-cli", "content": true, "origin": "plugin"}, []string{"plugin-build"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			test.args["action"] = "search"
			result := testutil.CallTool(t, srv, "sessions", test.args)
			if result.IsError {
				t.Fatalf("search: %s", testutil.ResultText(result))
			}
			got := listIDs(t, testutil.ResultText(result))
			if len(got) != len(test.want) || (len(got) == 1 && got[0] != test.want[0]) {
				t.Fatalf("ids = %v, want %v", got, test.want)
			}
		})
	}
	// Eligibility reaches the content query, so excluded sessions cannot use up its match cap.
	testutil.CallTool(t, srv, "sessions", map[string]any{"action": "search", "query": "weave-cli", "content": true})
	if len(svc.within) != 1 || svc.within[0].ID != "user-build" {
		t.Fatalf("content query scope = %+v, want only user-build", svc.within)
	}
	if result := testutil.CallTool(t, srv, "sessions", map[string]any{"action": "search", "query": "build", "origin": "robot"}); !result.IsError {
		t.Fatalf("invalid origin accepted: %s", testutil.ResultText(result))
	}
}

// listPageSessions returns n opencode sessions, newest first, named s0000 onward.
func listPageSessions(n int, now int64) []db.Session {
	out := make([]db.Session, 0, n)
	for i := range n {
		out = append(out, db.Session{ID: fmt.Sprintf("s%04d", i), Platform: "opencode", TimeUpdated: now - int64(i)})
	}
	return out
}

func TestSessionListPagesPastTheFirst500(t *testing.T) {
	svc := &fakeSessionService{sessions: listPageSessions(1200, time.Now().UnixMilli())}
	srv := sessionServer(t, svc)
	var all []string
	for _, offset := range []int{0, 500, 1000} {
		result := testutil.CallTool(t, srv, "sessions", map[string]any{"action": "list", "limit": 500, "offset": offset})
		if result.IsError {
			t.Fatalf("offset %d: %s", offset, testutil.ResultText(result))
		}
		all = append(all, listIDs(t, testutil.ResultText(result))...)
	}
	if len(all) != 1200 {
		t.Fatalf("paged %d sessions, want 1200", len(all))
	}
	for i, id := range all {
		if want := fmt.Sprintf("s%04d", i); id != want {
			t.Fatalf("row %d = %s, want %s (pages overlap or skip)", i, id, want)
		}
	}
	for _, offset := range []int{1200, 5000} {
		past := testutil.CallTool(t, srv, "sessions", map[string]any{"action": "list", "limit": 500, "offset": offset})
		if past.IsError || len(listIDs(t, testutil.ResultText(past))) != 0 {
			t.Fatalf("offset %d past the end = %q, want an empty page", offset, testutil.ResultText(past))
		}
	}
}

func TestSessionListCapStillAppliesWithoutOffset(t *testing.T) {
	svc := &fakeSessionService{sessions: listPageSessions(1200, time.Now().UnixMilli())}
	srv := sessionServer(t, svc)
	if got := listIDs(t, testutil.ResultText(testutil.CallTool(t, srv, "sessions", map[string]any{"action": "list"}))); len(got) != 100 {
		t.Fatalf("default page = %d rows, want 100", len(got))
	}
	if got := listIDs(t, testutil.ResultText(testutil.CallTool(t, srv, "sessions", map[string]any{"action": "list", "limit": 500}))); len(got) != 500 || got[0] != "s0000" {
		t.Fatalf("first page = %d rows starting %v, want 500 from s0000", len(got), got[:1])
	}
	for _, args := range []map[string]any{{"limit": 501}, {"offset": -1}} {
		args["action"] = "list"
		if result := testutil.CallTool(t, srv, "sessions", args); !result.IsError {
			t.Fatalf("args %v accepted: %s", args, testutil.ResultText(result))
		}
	}
}

func TestSessionListOffsetCountsFilteredRows(t *testing.T) {
	now := time.Now().UnixMilli()
	day := int64(24 * time.Hour / time.Millisecond)
	sessions := listPageSessions(600, now-2*day)
	sessions = append(sessions, db.Session{ID: "recent-a", Platform: "opencode", TimeUpdated: now}, db.Session{ID: "recent-b", Platform: "opencode", TimeUpdated: now - 1})
	svc := &fakeSessionService{sessions: sessions}
	srv := sessionServer(t, svc)
	got := listIDs(t, testutil.ResultText(testutil.CallTool(t, srv, "sessions", map[string]any{"action": "list", "since_days": 1, "offset": 1})))
	if len(got) != 1 || got[0] != "recent-b" {
		t.Fatalf("offset after since_days = %v, want [recent-b]", got)
	}
}

func TestSessionListFiltersByPlatform(t *testing.T) {
	now := time.Now().UnixMilli()
	svc := &fakeSessionService{sessions: []db.Session{
		{ID: "oc", Platform: "opencode", TimeUpdated: now},
		{ID: "cc", Platform: "claudecode", TimeUpdated: now - 1},
		{ID: "remote-cc", Platform: "r-box:claudecode", TimeUpdated: now - 2},
	}}
	srv := sessionServer(t, svc)
	got := listIDs(t, testutil.ResultText(testutil.CallTool(t, srv, "sessions", map[string]any{"action": "list", "platform": "claudecode"})))
	if len(got) != 1 || got[0] != "cc" {
		t.Fatalf("platform claudecode = %v, want [cc]", got)
	}
}
