package prworkflow

import (
	"context"
	"fmt"
	"testing"

	"github.com/ocman/ocman/internal/forge"
	"github.com/ocman/ocman/internal/state"
	"github.com/ocman/ocman/internal/state/statetest"
)

// Merging links from several executions keeps a watch from any of them.
func TestRebindMergesWatches(t *testing.T) {
	if err := New(Deps{}).Rebind(t.Context(), "root", "test", []string{"root"}); err != nil {
		t.Fatal(err)
	}
	db, err := state.Open(statetest.Path(t), Schema)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var changed []string
	m := New(Deps{DB: db, Changed: func(p, id string) { changed = append(changed, p+"/"+id) }})
	put := func(platform, id string, number int, watching bool) {
		t.Helper()
		payload := fmt.Sprintf(`{"platform":%q,"sessionId":%q,"remote":{"host":"forge","repo":"o/r"},"number":%d,"watching":%t}`, platform, id, number, watching)
		if _, err := db.SQL().Exec(`INSERT INTO session_pull_request VALUES(?,?,'forge','o/r',?,?)`, platform, id, number, payload); err != nil {
			t.Fatal(err)
		}
	}
	// PR 1: the target already watches; PR 2: only a retired execution watches.
	put("test", "root", 1, true)
	put("old", "b1", 1, false)
	put("test", "root", 2, false)
	put("old", "b1", 2, true)
	if err := m.Rebind(t.Context(), "root", "test", []string{"root", "b1"}); err != nil {
		t.Fatal(err)
	}
	rows, err := db.SQL().Query(`SELECT platform, session_id, number, json_extract(payload,'$.watching') FROM session_pull_request ORDER BY number`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var got []string
	for rows.Next() {
		var platform, id string
		var number int
		var watching bool
		if err := rows.Scan(&platform, &id, &number, &watching); err != nil {
			t.Fatal(err)
		}
		got = append(got, fmt.Sprint(platform, "/", id, "#", number, " ", watching))
	}
	if fmt.Sprint(got) != "[test/root#1 true test/root#2 true]" || fmt.Sprint(changed) != "[test/root]" {
		t.Fatalf("links %v changed %v", got, changed)
	}
}

// hookForge runs before once, at the start of the next PR read.
type hookForge struct {
	*fakeForge
	before func()
}

func (f *hookForge) LookupPR(ctx context.Context, repo string, number int) (forge.PR, error) {
	if before := f.before; before != nil {
		f.before = nil
		before()
	}
	return f.fakeForge.LookupPR(ctx, repo, number)
}

// A sweep that read its snapshot before a switch rekeyed the watch must not
// write it back under the retired key, where it would keep a hidden watch
// running that unlinking the visible link cannot stop.
func TestSweepDoesNotRestoreRekeyedWatch(t *testing.T) {
	x := newFixture(t)
	x.link(t)
	x.watch(t)
	x.f.checks = forge.CIStatus{State: forge.CIStateFailure, Checks: []forge.Check{{Name: "tests", State: forge.CIStateFailure}}}
	hooked := &hookForge{fakeForge: x.f, before: func() {
		if err := x.m.Rebind(t.Context(), "root", "test", []string{"s1"}); err != nil {
			t.Error(err)
		}
	}}
	x.m.d.ResolveForge = func(forge.Remote) (forge.Forge, bool) { return hooked, true }
	x.m.sweep(t.Context())
	keys := func() []string {
		t.Helper()
		rows, err := x.m.d.DB.SQL().Query(`SELECT platform||'/'||session_id FROM session_pull_request ORDER BY 1`)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var got []string
		for rows.Next() {
			var key string
			if err := rows.Scan(&key); err != nil {
				t.Fatal(err)
			}
			got = append(got, key)
		}
		return got
	}
	if got := keys(); fmt.Sprint(got) != "[test/root]" {
		t.Fatalf("links after overlapping sweep and switch: %v", got)
	}
	links, err := x.m.links(t.Context(), "test", "root")
	if err != nil || len(links) != 1 {
		t.Fatal(links, err)
	}
	if err := x.m.remove(t.Context(), links[0]); err != nil {
		t.Fatal(err)
	}
	if got := keys(); len(got) != 0 {
		t.Fatalf("watch survived unlink: %v", got)
	}
}

// A watch change whose link moved after it was read reports it missing rather
// than recreating it.
func TestChangeOfMovedLinkIsNotFound(t *testing.T) {
	x := newFixture(t)
	x.link(t)
	// Skipping every update stands in for a switch that moved the row.
	if _, err := x.m.d.DB.SQL().Exec(`CREATE TRIGGER moved BEFORE UPDATE ON session_pull_request BEGIN SELECT RAISE(IGNORE); END`); err != nil {
		t.Fatal(err)
	}
	x.request(t, "pull-requests", `{"action":"unwatch","host":"github.com","repo":"team/repo","number":42}`, 404)
	if committed, err := New(Deps{}).RebindTx(t.Context(), nil, "root", "test", []string{"s1"}); err != nil || committed == nil {
		t.Fatalf("rebind without storage: %v", err)
	}
}
