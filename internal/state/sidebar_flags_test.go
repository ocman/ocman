package state

import (
	"database/sql"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestSidebarFlagsReadRemotePreferencesInOneQuery(t *testing.T) {
	exporter := recordStateSQL(t)
	d := openTestStateDB(t)
	key := Key{Platform: "r-remote:test", SessionID: "session"}
	for _, err := range []error{
		d.MarkSessionSeen(t.Context(), key.Platform, key.SessionID, 20, true), d.PinSession(t.Context(), key.Platform, key.SessionID),
		d.SnoozeSession(t.Context(), key.Platform, key.SessionID, 9999999999999), d.ArchiveProject(t.Context(), "remote", "/repo"), d.SetSetting(t.Context(), "session.archive_resurface", "activity"),
	} {
		if err != nil {
			t.Fatal(err)
		}
	}
	exporter.Reset()
	flags, err := d.SidebarFlags(t.Context(), []Key{key}, []ProjectKey{{RemoteID: "remote", Root: "/repo"}})
	if err != nil {
		t.Fatal(err)
	}
	if flags.Seen[key].TimeUpdated != 20 || !flags.Seen[key].Interrupted || flags.Pinned[key] == 0 || flags.Snoozed[key] != 9999999999999 || flags.Projects[ProjectKey{RemoteID: "remote", Root: "/repo"}] == 0 || flags.Mode != "activity" {
		t.Fatalf("flags=%+v", flags)
	}
	queries := 0
	for _, span := range exporter.GetSpans() {
		if span.Name == "sql.conn.query" {
			queries++
		}
	}
	if queries != 1 {
		t.Fatalf("flag reads=%d", queries)
	}
	_ = d.Close()
	if _, err := d.SidebarFlags(t.Context(), []Key{key}, nil); err == nil {
		t.Fatal("closed store accepted flags read")
	}
	if _, err := d.SidebarSticky(t.Context()); err == nil {
		t.Fatal("closed store accepted sticky read")
	}
}

func TestSidebarFlagsReadOnlyRequestedIdentities(t *testing.T) {
	d := openTestStateDB(t)
	ctx := t.Context()
	const until = int64(9999999999999)
	// Quotes, non-ASCII and HTML characters must survive the JSON parameter.
	project := ProjectKey{RemoteID: "box", Root: `/repo "é" <&>`}
	archived, snoozed, unmarked := Key{"r-box:test", "archived"}, Key{"r-box:test", "snoozed"}, Key{"r-box:test", "unmarked"}
	for _, err := range []error{
		d.ArchiveSession(ctx, archived.Platform, archived.SessionID, 7), d.SnoozeSession(ctx, snoozed.Platform, snoozed.SessionID, until),
		d.MarkSessionSeen(ctx, archived.Platform, archived.SessionID, 3), d.PinSession(ctx, "r-box:test", "pinned"),
		// Same session IDs and roots under other owners.
		d.ArchiveSession(ctx, "r-other:test", unmarked.SessionID, 8), d.MarkSessionSeen(ctx, "r-other:test", unmarked.SessionID, 8), d.PinSession(ctx, "r-other:test", unmarked.SessionID),
		d.ArchiveProject(ctx, "box", project.Root), d.ArchiveProject(ctx, "other", project.Root),
	} {
		if err != nil {
			t.Fatal(err)
		}
	}
	// Repeated keys are harmless: pages may show one project many times.
	flags, err := d.SidebarFlags(ctx, []Key{archived, archived, snoozed, unmarked}, []ProjectKey{project, project, {RemoteID: "box", Root: "/unarchived"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(flags.Projects) != 1 || flags.Projects[project] == 0 {
		t.Fatalf("projects = %v", flags.Projects)
	}
	flags.Projects = nil
	want := SidebarFlags{Seen: map[Key]SeenSessionState{archived: {TimeUpdated: 3}}, Pinned: map[Key]int64{},
		Archived: map[Key]int64{archived: 7, snoozed: flags.Archived[snoozed]}, Snoozed: map[Key]int64{snoozed: until}, Mode: "halt"}
	if !reflect.DeepEqual(flags, want) || flags.Archived[snoozed] == 0 {
		t.Fatalf("flags = %+v, want %+v", flags, want)
	}
	if empty, err := d.SidebarFlags(ctx, nil, nil); err != nil || len(empty.Seen)+len(empty.Pinned)+len(empty.Archived)+len(empty.Snoozed)+len(empty.Projects) != 0 || empty.Mode != "halt" {
		t.Fatalf("empty request = %+v, %v", empty, err)
	}
	sticky, err := d.SidebarSticky(ctx)
	if wantSticky := map[Key]bool{snoozed: true, {"r-box:test", "pinned"}: true, {"r-other:test", unmarked.SessionID}: true}; err != nil || !reflect.DeepEqual(sticky, wantSticky) {
		t.Fatalf("sticky = %v, %v; want %v", sticky, err, wantSticky)
	}
}

func assertSidebarFlagPlans(t *testing.T, db *sql.DB) {
	t.Helper()
	for name, tc := range map[string]struct {
		query string
		args  []any
		want  []string
	}{
		"flags": {sidebarFlagsSQL, []any{`[]`, `[]`}, []string{
			"SEARCH s USING INDEX sqlite_autoindex_seen_session_1 (platform=? AND session_id=?)",
			"SEARCH p USING INDEX sqlite_autoindex_pinned_session_1 (platform=? AND session_id=?)",
			"SEARCH a USING INDEX sqlite_autoindex_archived_session_1 (platform=? AND session_id=?)",
			"SEARCH a USING INDEX sqlite_autoindex_archived_project_1 (remote_id=? AND project_root=?)",
		}},
		"sticky": {sidebarStickySQL, nil, []string{"archived_session USING COVERING INDEX archived_session_snoozed_idx"}},
	} {
		plan := stateQueryPlan(t, db, tc.query, tc.args...)
		for _, want := range tc.want {
			if !strings.Contains(plan, want) {
				t.Errorf("%s plan lacks %q:\n%s", name, want, plan)
			}
		}
	}
}

func TestSidebarFlagPlansSeekHistory(t *testing.T) {
	d := openTestStateDB(t)
	seedSidebarHistory(t, d)
	assertSidebarFlagPlans(t, d.db)
	// Planner statistics must not turn the seeks back into scans.
	if _, err := d.db.Exec(`ANALYZE`); err != nil {
		t.Fatal(err)
	}
	assertSidebarFlagPlans(t, d.db)
}

func TestSnoozedSessionIndexMigration(t *testing.T) {
	raw, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	raw.SetMaxOpenConns(1)
	if err := migrateTo(raw, 141); err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(`INSERT INTO archived_session(platform,session_id,session_time_updated,archived_at,snoozed_until) VALUES('p','archived',1,1,0),('p','snoozed',1,1,5)`); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := migrate(raw); err != nil {
			t.Fatal(err)
		}
	}
	assertSidebarFlagPlans(t, raw)
	var rows int
	if err := raw.QueryRow(`SELECT count(*) FROM archived_session`).Scan(&rows); err != nil || rows != 2 {
		t.Fatalf("archives after migration = %d, %v", rows, err)
	}
}

// seedSidebarHistory matches a real hub: 6,054 seen, 19,451 archived, 5 pins.
func seedSidebarHistory(tb testing.TB, d *DB) {
	tb.Helper()
	if _, err := d.db.Exec(`WITH RECURSIVE n(x) AS (VALUES(1) UNION ALL SELECT x+1 FROM n WHERE x<6054)
	 INSERT INTO seen_session(platform,session_id,session_time_updated,seen_at,interrupted) SELECT 'local','session-'||x,x,x,0 FROM n;
	 WITH RECURSIVE n(x) AS (VALUES(1) UNION ALL SELECT x+1 FROM n WHERE x<19451)
	 INSERT INTO archived_session(platform,session_id,session_time_updated,archived_at) SELECT 'local','session-'||x,x,x FROM n;
	 WITH RECURSIVE n(x) AS (VALUES(1) UNION ALL SELECT x+1 FROM n WHERE x<5)
	 INSERT INTO pinned_session(platform,session_id,pinned_at) SELECT 'local','session-'||x,x FROM n`); err != nil {
		tb.Fatal(err)
	}
}
