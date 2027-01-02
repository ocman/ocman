package sidebar

import (
	"cmp"
	"database/sql"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/statev2"
)

// wideCleanupInventory is the full sidebar row with the cleanup inventory's
// source membership, kept as an independent oracle.
const wideCleanupInventory = observationsCTE + haltsCTE + sessionColumns + `
 FROM main.session_sidebar s JOIN main.instance i ON i.id=s.instance_id
 JOIN core.session_catalog c ON c.id=s.id AND c.owner_id=i.owner_id AND c.platform=i.platform AND c.source_key=i.source_key` + sessionJoins + `
 AND s.source_deleted=0 AND s.is_subagent=0` + sessionPageFilters

func cleanupFields(rows []db.Session) []db.Session {
	out := []db.Session{}
	for _, s := range rows {
		out = append(out, db.Session{ID: s.ID, ParentID: s.ParentID, Title: s.Title, Directory: s.Directory, TimeUpdated: s.TimeUpdated, Status: s.Status,
			LiveConnection: s.LiveConnection, PendingPermission: s.PendingPermission, PendingQuestion: s.PendingQuestion})
	}
	slices.SortFunc(out, func(a, b db.Session) int { return cmp.Compare(a.ID, b.ID) })
	return out
}

func TestCleanupInventoryMatchesSidebarRows(t *testing.T) {
	r, core, history := sidebarInventory(t, 60)
	conn, err := sql.Open("sqlite", history.FilePath())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	// Every stored status, failures, native children, hidden helpers, deleted
	// rows, missing directories and a second source of the same platform.
	if _, err := conn.Exec(`INSERT INTO instance(id,owner_id,platform,source_key,name) VALUES('retained','owner','test','retained','');
	 UPDATE session_sidebar SET inferred_status=CASE updated_at%7 WHEN 0 THEN 'busy' WHEN 1 THEN 'waiting' WHEN 2 THEN 'error' WHEN 3 THEN 'interrupted' WHEN 4 THEN 'done' WHEN 5 THEN 'unknown' ELSE '' END,
	  last_finish=CASE WHEN updated_at%5=0 THEN 'tool-calls' ELSE 'stop' END,last_role=CASE WHEN updated_at%11=0 THEN 'user' ELSE 'assistant' END,
	  last_error=CASE WHEN updated_at%13=0 THEN 'Broken' ELSE '' END,title='t'||updated_at,parent_id=CASE WHEN updated_at%9=0 THEN 'parent' ELSE '' END,
	  source_deleted=(updated_at%17=0),is_subagent=(updated_at%19=0),source_child=(updated_at%9=0),directory=CASE WHEN updated_at%8=0 THEN '' ELSE directory END;
	 UPDATE session SET instance_id='retained' WHERE updated_at=59;
	 UPDATE session_sidebar SET instance_id='retained' WHERE updated_at=59`); err != nil {
		t.Fatal(err)
	}
	if _, err := core.SQL().Exec(`UPDATE session_catalog SET purged=1 WHERE updated_at=22;
	 UPDATE session_catalog SET source_key='other' WHERE updated_at=25;
	 UPDATE session_catalog SET source_key='retained' WHERE updated_at=59;
	 UPDATE session_catalog SET parent_native_id='native-10' WHERE updated_at=11;
	 INSERT INTO pinned_session SELECT 'test',id,1 FROM session_catalog WHERE updated_at IN (17,19);
	 INSERT INTO setting(key,value,updated_at) SELECT 'session.halt.latest.'||id,'',99 FROM session_catalog WHERE updated_at=12`); err != nil {
		t.Fatal(err)
	}
	observed := map[string]statev2.SidebarObservation{}
	for i, o := range []statev2.SidebarObservation{{Status: "busy"}, {Status: "busy", PendingPermission: true}, {Status: "idle"}, {Status: "limited", ResetsAt: 5},
		{Status: "waiting", PendingQuestion: true}, {Status: "idle", BackgroundTasks: 1}} {
		observed[sessionAt(t, core.SQL(), 9+i)] = o
	}
	scope := statev2.Instance{OwnerID: "owner", Platform: "test", SourceKey: "source"}
	if err := history.BeginSidebarGeneration(t.Context(), scope, "g"); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name    string
		expires time.Time
		live    bool
		scope   Scope
	}{
		{"connected", time.Now().Add(time.Hour), false, Scope{}},
		{"connected, in-memory observations", time.Now().Add(time.Hour), true, Scope{}},
		{"lease expired", time.Now().Add(-time.Hour), false, Scope{}},
		{"one source", time.Now().Add(time.Hour), false, Scope{Scoped: true}},
		{"retained source", time.Now().Add(time.Hour), false, Scope{Scoped: true, Sources: []string{"retained"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := history.ReplaceSidebarObservations(t.Context(), scope, "g", tc.expires.UnixMilli(), observed); err != nil {
				t.Fatal(err)
			}
			r.snapshots = nil
			if tc.live {
				r.snapshots = history.SidebarLiveJSON
			}
			tc.scope.Owner, tc.scope.Platform, tc.scope.Source, tc.scope.Generation = "owner", "test", "source", "g"
			wide, err := r.sessionsFor(t.Context(), []Scope{tc.scope}, platforms.SidebarQuery{}, wideCleanupInventory)
			if err != nil {
				t.Fatal(err)
			}
			got, err := r.Sessions(t.Context(), tc.scope, platforms.SidebarQuery{CleanupInventory: true})
			if err != nil || len(got) < 40 {
				t.Fatalf("%d rows, %v", len(got), err)
			}
			if a, b := cleanupFields(got), cleanupFields(wide); !reflect.DeepEqual(a, b) {
				t.Fatalf("cleanup inventory differs\n got %+v\nwant %+v", a, b)
			}
		})
	}
}

func sessionAt(t *testing.T, conn *sql.DB, updated int) string {
	t.Helper()
	var id string
	if err := conn.QueryRow(`SELECT id FROM session_catalog WHERE updated_at=?`, updated).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func TestCleanupInventoryRejectsWhatItCannotAnswer(t *testing.T) {
	r, _, _ := sidebarInventory(t, 2)
	scope := Scope{Owner: "owner", Platform: "test"}
	for name, q := range map[string]platforms.SidebarQuery{
		"directory": {Directory: "/one"}, "limit": {Limit: 1}, "since": {Since: 1}, "ids": {IncludeIDs: []string{"x"}},
	} {
		q.CleanupInventory = true
		if _, err := r.Sessions(t.Context(), scope, q); err == nil {
			t.Errorf("ignored the %s filter", name)
		}
	}
	all := platforms.SidebarQuery{CleanupInventory: true}
	for name, scopes := range map[string][]Scope{"no owner": {{Platform: "test"}}, "no platform": {{Owner: "owner"}}, "mixed owners": {scope, {Owner: "other", Platform: "test"}}} {
		if _, err := r.SessionsFor(t.Context(), scopes, all); err == nil {
			t.Errorf("accepted %s", name)
		}
	}
	if rows, err := r.SessionsFor(t.Context(), nil, all); err != nil || len(rows) != 0 {
		t.Errorf("no scopes = %v, %v", rows, err)
	}
	_ = r.Close()
	if _, err := r.Sessions(t.Context(), scope, all); err == nil {
		t.Error("read a closed store")
	}
}

func BenchmarkCleanupInventory(b *testing.B) {
	r, _, _ := sidebarInventory(b, 10000)
	scope := []Scope{{Owner: "owner", Platform: "test", Source: "source", Generation: "g"}}
	b.Run("sidebar row", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if _, err := r.sessionsFor(b.Context(), scope, platforms.SidebarQuery{}, wideCleanupInventory); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("cleanup row", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if _, err := r.SessionsFor(b.Context(), scope, platforms.SidebarQuery{CleanupInventory: true}); err != nil {
				b.Fatal(err)
			}
		}
	})
}
