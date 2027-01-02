package worktreecleanup

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	"github.com/ocman/ocman/internal/statev2"
)

func (f *storedFixture) exec(t testing.TB, statement string, args ...any) {
	t.Helper()
	conn, err := sql.Open("sqlite", f.stored.History.FilePath())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := conn.Exec(statement, args...); err != nil {
		t.Fatal(err)
	}
}

func byID(rows []StoredSession) []StoredSession {
	slices.SortFunc(rows, func(a, b StoredSession) int { return cmp.Compare(a.Route+a.ID, b.Route+b.ID) })
	return rows
}

// A scoped read decides about deleting a checkout, so it must return exactly what
// the full read holds for it, whatever happened in other directories.
func TestCheckoutReadMatchesFilteredFullRead(t *testing.T) {
	f, _ := newStoredFixture(t)
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	real, link := filepath.Join(root, "checkout"), filepath.Join(root, "link")
	if err := os.MkdirAll(filepath.Join(real, "sub"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	ids := map[string]string{}
	for _, s := range []struct{ platform, native, parent, dir string }{
		{"live", "outside-parent", "", "/projects/repo"},
		{"live", "inside-child", "outside-parent", testPath},
		{"live", "inside-parent", "", testPath},
		{"live", "outside-child", "inside-parent", "/projects/repo"},
		{"live", "outside-grandchild", "outside-child", "/elsewhere"},
		{"live", "halted-child", "inside-parent", "/projects/repo"},
		{"live", "legacy-halted-child", "inside-parent", "/projects/repo"},
		{"live", "halted-deleted", "inside-parent", "/projects/repo"},
		{"live", "halted-purged", "inside-parent", "/projects/repo"},
		{"live", "busy", "", testPath + "/nested/deep"},
		{"gone", "prompted", "", testPath + "/nested"},
		{"gone", "uncleaned", "", "/projects/.worktrees//repo/session-1/"},
		{"gone", "dotted", "", "/projects/.worktrees/repo/./other/../session-1"},
		{"gone", "prefix", "", testPath + "0"},
		{"gone", "no-directory", "", ""},
		{"gone", "deleted", "", testPath},
		{"gone", "purged", "", testPath},
		{"gone", "unknown", "", testPath},
		{"gone", "unfinished", "", testPath},
		{"gone", "no-facts", "", testPath},
		{"live", "real", "", real},
		{"live", "linked", "", link},
		{"gone", "linked-nested", "", link + "/sub"},
	} {
		ids[s.native] = f.add(t, s.platform, s.native, s.parent, s.dir)
	}
	f.exec(t, `UPDATE session SET source_deleted=1 WHERE id IN (?,?)`, ids["deleted"], ids["halted-deleted"])
	f.exec(t, `UPDATE session_sidebar SET last_finish='',last_role='user' WHERE id=?`, ids["unfinished"])
	f.exec(t, `DELETE FROM analytics_fact WHERE session_id=?`, ids["no-facts"])
	execFixtureSQL(t, f.fixture, `PRAGMA foreign_keys=OFF`)
	for _, statement := range []string{
		`UPDATE session_catalog SET purged=1 WHERE native_id IN ('purged','halted-purged')`,
		`DELETE FROM session_catalog WHERE native_id='unknown'`,
		`UPDATE session_catalog SET legacy_keys=(native_id='legacy-halted-child')`,
	} {
		execFixtureSQL(t, f.fixture, statement)
	}
	f.stored.Halts = func(context.Context) (map[string]int64, error) {
		return map[string]int64{ids["halted-child"]: 70, "legacy-halted-child": 90, "halted-child": 999, ids["halted-deleted"]: 999, ids["halted-purged"]: 999,
			ids["inside-parent"]: 50, ids["busy"]: 60, "nobody": 999}, nil
	}
	observed := map[string]statev2.SidebarObservation{
		ids["inside-child"]: {Status: "busy", PendingPermission: true}, ids["outside-grandchild"]: {Status: "busy", PendingQuestion: true},
		ids["busy"]: {Status: "busy", BackgroundTasks: 2, BackgroundServices: 1}, ids["real"]: {Status: "idle"},
	}
	f.observe(t, "live", observed)
	f.observe(t, "gone", map[string]statev2.SidebarObservation{ids["prompted"]: {Status: "waiting", PendingPermission: true}})

	for name, connected := range map[string]func(string) bool{
		"one connected": func(route string) bool { return route == "live" },
		"all connected": func(string) bool { return true },
		"none":          func(string) bool { return false },
	} {
		full, err := f.stored.Read(t.Context(), connected)
		if err != nil {
			t.Fatal(err)
		}
		for _, tc := range []struct {
			path string
			uses func(root, dir string) bool
			want int
		}{
			{testPath, within, 9}, {testPath, usesCheckout, 9}, {testPath + "/nested", within, 2}, {testPath + "0", within, 1},
			{real, within, 1}, {real, usesCheckout, 3}, {link, usesCheckout, 2}, {"/projects", within, 14}, {"/nowhere", within, 0}, {"", within, 0},
		} {
			uses := func(dir string) bool { return tc.uses(tc.path, dir) }
			var want []StoredSession
			for _, s := range full {
				if uses(s.Directory) {
					want = append(want, s)
				}
			}
			got, err := f.stored.ReadIn(t.Context(), connected, uses)
			if err != nil {
				t.Fatal(err)
			}
			if len(got) != tc.want || !reflect.DeepEqual(byID(got), byID(want)) {
				t.Errorf("%s, %q: read %d, expected %d\n got %+v\nwant %+v", name, tc.path, len(got), tc.want, got, want)
			}
			if name != "one connected" || tc.path != testPath {
				continue
			}
			i := slices.IndexFunc(got, func(s StoredSession) bool { return s.ID == ids["inside-parent"] })
			if s := got[i]; !s.PendingQuestion || s.LastHaltAt != 90 {
				t.Errorf("prompt and halt of descendants in other directories are missing: %+v", s)
			}
		}
	}
}

// Anything that makes the whole inventory unreliable must stop a check of one
// checkout too, also when the cause is a session somewhere else.
func TestCheckoutReadFailsClosedLikeTheFullRead(t *testing.T) {
	for _, tc := range []struct {
		name  string
		fails bool
		setup func(*testing.T, *storedFixture, string)
	}{
		{"healthy", false, func(*testing.T, *storedFixture, string) {}},
		{"no sidebar row elsewhere", true, func(t *testing.T, f *storedFixture, id string) {
			f.exec(t, `DELETE FROM session_sidebar WHERE id=?`, id)
		}},
		{"no sidebar row for a deleted session", false, func(t *testing.T, f *storedFixture, id string) {
			f.exec(t, `UPDATE session SET source_deleted=1 WHERE id=?`, id)
			f.exec(t, `DELETE FROM session_sidebar WHERE id=?`, id)
		}},
		{"another source elsewhere", true, func(t *testing.T, f *storedFixture, id string) {
			execFixtureSQL(t, f.fixture, `UPDATE session_catalog SET source_key='other' WHERE id='`+id+`'`)
		}},
		{"another owner elsewhere", true, func(t *testing.T, f *storedFixture, id string) {
			execFixtureSQL(t, f.fixture, `UPDATE session_catalog SET owner_id='other' WHERE id='`+id+`'`)
		}},
		{"another source for a deleted session", false, func(t *testing.T, f *storedFixture, id string) {
			execFixtureSQL(t, f.fixture, `UPDATE session_catalog SET source_key='other' WHERE id='`+id+`'`)
			f.exec(t, `UPDATE session SET source_deleted=1 WHERE id=?`, id)
		}},
		{"another source for a purged session", false, func(t *testing.T, f *storedFixture, id string) {
			execFixtureSQL(t, f.fixture, `UPDATE session_catalog SET source_key='other',purged=1 WHERE id='`+id+`'`)
		}},
		{"connection unreadable", true, func(_ *testing.T, f *storedFixture, _ string) {
			f.stored.Connection = func(context.Context, string, string) (string, error) { return "", errors.New("unreadable") }
		}},
		{"halts unreadable", true, func(_ *testing.T, f *storedFixture, _ string) {
			f.stored.Halts = func(context.Context) (map[string]int64, error) { return nil, errors.New("unreadable") }
		}},
		{"observations unreadable", true, func(t *testing.T, f *storedFixture, _ string) {
			f.exec(t, `DROP TABLE sidebar_session_observation`)
		}},
		{"facts unreadable", true, func(t *testing.T, f *storedFixture, _ string) { f.exec(t, `DROP TABLE analytics_fact`) }},
		{"catalogue unreadable", true, func(_ *testing.T, f *storedFixture, _ string) { _ = f.store.Close() }},
		{"history unreadable", true, func(_ *testing.T, f *storedFixture, _ string) { _ = f.stored.History.Close() }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, _ := newStoredFixture(t)
			tc.setup(t, f, f.add(t, "gone", "other", "", "/projects/repo"))
			connected := func(string) bool { return true }
			if _, err := f.stored.Read(t.Context(), connected); (err != nil) != tc.fails {
				t.Errorf("full read: %v", err)
			}
			// A checkout that nobody uses may not be trusted more easily.
			for _, path := range []string{testPath, "/nobody/uses/this"} {
				if _, err := f.stored.ReadIn(t.Context(), connected, func(dir string) bool { return within(path, dir) }); (err != nil) != tc.fails {
					t.Errorf("checkout read of %s: %v", path, err)
				}
			}
		})
	}
}

// BenchmarkCheckoutRead compares both reads for one checkout among 20,000
// sessions with ten messages each.
func BenchmarkCheckoutRead(b *testing.B) {
	f := newStoredFixtureTB(b)
	f.add(b, "gone", "first", "", "/projects/repo")
	f.exec(b, `WITH RECURSIVE n(x) AS (VALUES(1) UNION ALL SELECT x+1 FROM n WHERE x<20000)
		INSERT INTO session(instance_id,id,title,directory,created_at,updated_at,source_deleted,revision,extensions,parent_id,project_id,read_format,is_subagent)
		SELECT 'gone',printf('ocm_%08d-0000-4000-8000-%012d',x,x),'title','/projects/.worktrees/repo/s'||(x/10),x,x,0,1,'{}','','',1,0 FROM n`)
	f.exec(b, `INSERT INTO session_sidebar SELECT instance_id,id,title,directory,project_id,parent_id,created_at,updated_at,updated_at,0,0,0,'','','assistant','stop','' FROM session WHERE title='title'`)
	f.exec(b, `WITH RECURSIVE n(x) AS (VALUES(1) UNION ALL SELECT x+1 FROM n WHERE x<10)
		INSERT INTO analytics_fact SELECT s.instance_id,s.id,s.id||x,x,CASE WHEN x%2 THEN 'user' ELSE 'assistant' END,'p','m','',0,0,0,0,0,x,x,0,0,0,0,0,'stop',0,1,1 FROM session s,n WHERE s.title='title'`)
	if _, err := f.store.SQL().Exec(`WITH RECURSIVE n(x) AS (VALUES(1) UNION ALL SELECT x+1 FROM n WHERE x<20000)
		INSERT INTO session_catalog(id,owner_id,platform,directory,title,origin,creation_state,source_key,native_id,created_at,updated_at)
		SELECT printf('ocm_%08d-0000-4000-8000-%012d',x,x),'owner','gone','','title','external','ready','gone-source','n'||x,x,x FROM n`); err != nil {
		b.Fatal(err)
	}
	connected := func(string) bool { return true }
	uses := func(dir string) bool { return within("/projects/.worktrees/repo/s7", dir) }
	b.Run("every session", func(b *testing.B) {
		for b.Loop() {
			rows, err := f.stored.Read(b.Context(), connected)
			if rows = slices.DeleteFunc(rows, func(s StoredSession) bool { return !uses(s.Directory) }); err != nil || len(rows) != 10 {
				b.Fatal(len(rows), err)
			}
		}
	})
	b.Run("one checkout", func(b *testing.B) {
		for b.Loop() {
			if rows, err := f.stored.ReadIn(b.Context(), connected, uses); err != nil || len(rows) != 10 {
				b.Fatal(len(rows), err)
			}
		}
	})
}
