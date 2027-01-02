package prworkflow

import (
	"database/sql"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ocman/ocman/internal/state"
	"github.com/ocman/ocman/internal/state/statetest"
)

// backgroundSchemaVersion is the schema before the background index.
const backgroundSchemaVersion = 6

func backgroundPlan(t testing.TB, db *sql.DB) string {
	t.Helper()
	rows, err := db.QueryContext(t.Context(), `EXPLAIN QUERY PLAN `+backgroundCountsSQL)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var plan []string
	for rows.Next() {
		var id, parent, unused int
		var detail string
		if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
			t.Fatal(err)
		}
		plan = append(plan, detail)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return strings.Join(plan, "\n")
}

// SQLite uses a partial index only while the query repeats its predicate. When
// this fails after changing the query, append a migration with a new index.
func TestBackgroundCountsReadsOnlyMatchingLinks(t *testing.T) {
	db := statetest.Open(t, Schema)
	const want = "SCAN session_pull_request USING INDEX session_pull_request_background"
	if plan := backgroundPlan(t, db.ReadOnlySQL()); plan != want {
		t.Fatalf("plan = %q, want %q", plan, want)
	}
}

// seedLinks stores n settled links and one link for each way to match or to
// narrowly miss the background predicate.
func seedLinks(t testing.TB, db *sql.DB, n, payloadBytes int) {
	t.Helper()
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	insert := func(session string, number int, payload string) {
		if _, err := tx.Exec(`INSERT INTO session_pull_request(session_id,host,repo,number,payload) VALUES(?,'github.com','team/repo',?,?)`, session, number, payload); err != nil {
			t.Fatal(err)
		}
	}
	body := strings.Repeat("x", payloadBytes)
	for i := range n {
		insert(fmt.Sprintf("settled-%06d", i), 1, `{"pr":{"body":"`+body+`","status":"merged"},"watching":false,"Pending":""}`)
	}
	insert("watched", 1, `{"pr":{"status":"open"},"watching":true,"Pending":""}`)
	insert("watched", 2, `{"pr":{"status":"merged"},"watching":true,"Pending":"x"}`)
	insert("pending", 1, `{"pr":{"status":"open"},"watching":false,"Pending":"x"}`)
	insert("pending-without-status", 1, `{"Pending":"x"}`)
	insert("pending-merged", 1, `{"pr":{"status":"merged"},"watching":false,"Pending":"x"}`)
	insert("pending-closed", 1, `{"pr":{"status":"closed"},"watching":false,"Pending":"x"}`)
	insert("idle", 1, `{"pr":{"status":"open"},"watching":false,"Pending":""}`)
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}

func TestBackgroundIndexUpgradeKeepsCounts(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.db")
	old := Schema
	old.Migrations = old.Migrations[:backgroundSchemaVersion]
	for _, schema := range []state.ModuleSchema{old, Schema, old} { // upgrade, then an older build again
		db, err := state.Open(path, schema)
		if err != nil {
			t.Fatal(err)
		}
		var links int
		if err := db.SQL().QueryRow(`SELECT count(*) FROM session_pull_request`).Scan(&links); err != nil {
			t.Fatal(err)
		}
		if links == 0 {
			seedLinks(t, db.SQL(), 3, 10)
		}
		rows, err := db.SQL().Query(backgroundCountsSQL)
		if err != nil {
			t.Fatal(err)
		}
		got := map[string]int{}
		for rows.Next() {
			var platform, session string
			var count int
			if err := rows.Scan(&platform, &session, &count); err != nil {
				t.Fatal(err)
			}
			got[session] = count
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		if len(got) != 3 || got["watched"] != 2 || got["pending"] != 1 || got["pending-without-status"] != 1 {
			t.Fatalf("counts = %v", got)
		}
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

// The shape of a heavily used database: 9,000 links, 25 MB of payload, and
// only a few that are watched.
func BenchmarkBackgroundCounts(b *testing.B) {
	db := statetest.Open(b, Schema)
	seedLinks(b, db.SQL(), 9000, 2800)
	m := New(Deps{DB: db})
	b.ReportAllocs()
	for b.Loop() {
		if counts, err := m.BackgroundCounts(b.Context()); err != nil || len(counts) != 3 {
			b.Fatal(counts, err)
		}
	}
}
