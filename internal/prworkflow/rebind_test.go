package prworkflow

import (
	"fmt"
	"testing"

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
