package sessionlifecycle

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/ocman/ocman/internal/state/statetest"
)

func seedDrafts(t testing.TB, db *sql.DB, phase string, n, requestBytes int) {
	t.Helper()
	request := `{"platform":"opencode","send":{"text":"` + strings.Repeat("x", requestBytes) + `"}}`
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	for i := range n {
		if _, err := tx.Exec(`INSERT INTO conversation_draft(id,metadata,phase,request,result,steps,created_at)
			VALUES(?,'{"title":"t"}',?,?,'{"sessionId":"native"}','{"prompt":"done"}',?)`,
			fmt.Sprintf("ocm_%s-%06d", phase, i), phase, request, i); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}

// A visible dashboard lists drafts every five seconds. Finished drafts keep
// their submitted request, attachments included, which the list never returns.
func TestDraftListDoesNotReadFinishedRequests(t *testing.T) {
	db := statetest.Open(t, Schema).SQL()
	const rows, size = 50, 200_000
	seedDrafts(t, db, "ready", rows, size)
	store := draftStore{db}
	// A failed benchmark reports zero allocations, so its error is kept here.
	var failure error
	result := testing.Benchmark(func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			drafts, err := store.list(t.Context())
			if err == nil && len(drafts) != rows {
				err = fmt.Errorf("listed %d drafts, want %d", len(drafts), rows)
			}
			if err != nil {
				failure = err
				b.FailNow()
			}
		}
	})
	if failure != nil || result.N == 0 {
		t.Fatalf("listing drafts ran %d times: %v", result.N, failure)
	}
	if got := result.AllocedBytesPerOp(); got > rows*size/10 {
		t.Fatalf("listing %d finished drafts allocated %d bytes", rows, got)
	}
}

func TestDraftListKeepsRequestsOfUnfinishedDrafts(t *testing.T) {
	db := statetest.Open(t, Schema).SQL()
	phases := []string{"accepted", "starting", "delivering", "failed", "interrupted", "ready"}
	for _, phase := range phases {
		seedDrafts(t, db, phase, 1, 10)
	}
	drafts, err := (draftStore{db}).list(t.Context())
	if err != nil || len(drafts) != len(phases) {
		t.Fatalf("list = %d drafts, %v", len(drafts), err)
	}
	for _, listed := range drafts {
		if listed.Phase == "ready" {
			if listed.Request != nil || listed.Result != nil || listed.Steps != nil {
				t.Fatalf("finished draft kept its payload: %+v", listed)
			}
			continue
		}
		stored, err := (draftStore{db}).get(t.Context(), listed.ID)
		if err != nil {
			t.Fatal(err)
		}
		got, _ := json.Marshal(listed)
		want, _ := json.Marshal(stored)
		if string(got) != string(want) {
			t.Fatalf("%s: listed %s, stored %s", listed.Phase, got, want)
		}
	}
}

func TestArchivedSetupIDs(t *testing.T) {
	db := statetest.Open(t, Schema).SQL()
	for _, phase := range []string{"draft", "accepted", "starting", "delivering", "ready", "failed"} {
		seedDrafts(t, db, phase, 2, 10)
		if _, err := db.Exec(`INSERT INTO archived_session(platform,session_id,session_time_updated,archived_at) VALUES('p',?,1,1)`,
			"ocm_"+phase+"-000000"); err != nil {
			t.Fatal(err)
		}
	}
	ids, err := NewModule(Deps{DB: db}).ArchivedSetupIDs(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(ids) != 3 || !ids["ocm_accepted-000000"] || !ids["ocm_starting-000000"] || !ids["ocm_delivering-000000"] {
		t.Fatalf("archived setups = %v", ids)
	}
}

// Every sidebar page asks this, and normally no setup is in flight, so the
// drafts must drive the query rather than all archived sessions.
func TestArchivedSetupIDsStartsFromDrafts(t *testing.T) {
	db := statetest.Open(t, Schema).SQL()
	rows, err := db.Query(`EXPLAIN QUERY PLAN ` + archivedSetupQuery)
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
	if len(plan) == 0 || !strings.HasPrefix(plan[0], "SCAN conversation_draft") {
		t.Fatalf("plan = %q", plan)
	}
}

func BenchmarkDraftList(b *testing.B) {
	db := statetest.Open(b, Schema).SQL()
	seedDrafts(b, db, "ready", 1100, 49_000)
	b.ReportAllocs()
	for b.Loop() {
		if _, err := (draftStore{db}).list(b.Context()); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkArchivedSetupIDs(b *testing.B) {
	for _, inFlight := range []int{0, 1} {
		for _, archived := range []int{1000, 24000} {
			b.Run(fmt.Sprintf("inflight=%d/archived=%d", inFlight, archived), func(b *testing.B) {
				db := statetest.Open(b, Schema).SQL()
				seedDrafts(b, db, "ready", 1100, 1000)
				seedDrafts(b, db, "starting", inFlight, 1000)
				if _, err := db.Exec(`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i<?)
					INSERT INTO archived_session(platform,session_id,session_time_updated,archived_at)
					SELECT 'p','ocm_00000000-0000-4000-8000-'||printf('%012d',i),1,1 FROM n`, archived); err != nil {
					b.Fatal(err)
				}
				m := NewModule(Deps{DB: db})
				b.ReportAllocs()
				for b.Loop() {
					if _, err := m.ArchivedSetupIDs(b.Context()); err != nil {
						b.Fatal(err)
					}
				}
			})
		}
	}
}
