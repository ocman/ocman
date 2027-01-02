package statev2

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"testing"
	"time"
)

// TestOutboxRetentionUpgradeAddsIndexAndKeepsHistory verifies projection-era
// databases upgrade in place: the appended migration creates the index
// without touching stored history.
func TestOutboxRetentionUpgradeAddsIndexAndKeepsHistory(t *testing.T) {
	path := filepath.Join(t.TempDir(), "history.db")
	d, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	register(t, d, "first")
	commit(t, d, fixture("first"))
	if _, err := d.db.Exec(`DROP INDEX change_outbox_instance; ` + dropSessionMessages + `PRAGMA user_version=` + fmt.Sprint(migrationIndex(t, outboxRetentionSchema))); err != nil {
		d.Close()
		t.Fatal(err)
	}
	d.Close()
	d, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	var indexes, outbox int
	if err := d.db.QueryRow(`SELECT count(*) FROM sqlite_master WHERE name='change_outbox_instance'`).Scan(&indexes); err != nil || indexes != 1 {
		t.Fatalf("outbox instance index after upgrade=%d err=%v", indexes, err)
	}
	if err := d.db.QueryRow(`SELECT count(*) FROM change_outbox`).Scan(&outbox); err != nil || outbox != 1 {
		t.Fatalf("outbox history after upgrade=%d err=%v", outbox, err)
	}
}

// outboxRows reads the raw outbox state for assertions.
func outboxRows(t *testing.T, d *DB) map[string]struct {
	rows int
	top  int64
} {
	t.Helper()
	rows, err := d.db.QueryContext(t.Context(), `SELECT instance_id,count(*),max(sequence) FROM change_outbox GROUP BY instance_id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := map[string]struct {
		rows int
		top  int64
	}{}
	for rows.Next() {
		var id string
		var count int
		var top int64
		if err := rows.Scan(&id, &count, &top); err != nil {
			t.Fatal(err)
		}
		out[id] = struct {
			rows int
			top  int64
		}{count, top}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// outboxCommit appends one content commit, which appends one outbox row.
func outboxCommit(t *testing.T, d *DB, instance, session string, at int64) {
	t.Helper()
	commit(t, d, Batch{Session: Session{Key: Key{InstanceID: instance, SessionID: session}, Title: session, Directory: "/repo",
		CreatedAt: at, UpdatedAt: at, Extensions: json.RawMessage(`{}`)},
		Messages: []Message{{ID: "m", Role: "assistant", CreatedAt: at, CompletedAt: at}}})
}

func outboxInterleave(t *testing.T, d *DB, round int) {
	t.Helper()
	for _, instance := range []string{"first", "foreign", "second"} {
		outboxCommit(t, d, instance, fmt.Sprintf("session-%d", round), int64(100+round))
	}
}

// TestOutboxPruneKeepsWatermarksAndInvalidation is the multi-owner retention
// test: pruning leaves every owner's ProjectVersion and every cache row's
// trusted watermark unchanged, and a fresh content commit still invalidates.
func TestOutboxPruneKeepsWatermarksAndInvalidation(t *testing.T) {
	d := openTestDB(t)
	register(t, d, "second")
	for _, instance := range []Instance{{ID: "foreign", OwnerID: "other", Platform: "test", SourceKey: "foreign"}, {ID: "solo", OwnerID: "third", Platform: "test", SourceKey: "solo"}} {
		if err := d.RegisterInstance(t.Context(), instance); err != nil {
			t.Fatal(err)
		}
	}
	for round := 0; round < 5; round++ {
		outboxInterleave(t, d, round)
	}
	// Only "solo" commits once; it pins any horizon that ignores per-owner tops.
	outboxCommit(t, d, "solo", "session-last", 900)
	versions := map[string]int64{}
	for _, owner := range []string{"owner", "other", "third"} {
		v, err := d.ProjectVersion(t.Context(), owner)
		if err != nil || v == 0 {
			t.Fatalf("owner %q: %d %v", owner, v, err)
		}
		versions[owner] = v
	}
	before := outboxRows(t, d)
	cached := map[string][]byte{}
	at := time.UnixMilli(1234)
	for _, owner := range []string{"owner", "other", "third"} {
		cached[owner] = []byte(`[{"directory":"/repo"}]`)
		if err := d.SaveProjectsCache(t.Context(), owner, cached[owner], at); err != nil {
			t.Fatal(err)
		}
	}

	deleted, err := d.PruneChangeOutbox(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if deleted == 0 {
		t.Fatal("multi-commit instances expected to shed rows")
	}
	after := outboxRows(t, d)
	for owner, v := range versions {
		got, err := d.ProjectVersion(t.Context(), owner)
		if err != nil || got != v {
			t.Fatalf("pruning changed ProjectVersion(%q): %d -> %d (%v)", owner, v, got, err)
		}
	}
	for _, instance := range []string{"first", "foreign", "second"} {
		if got := after[instance]; got.top != before[instance].top || got.rows == 0 || got.rows >= before[instance].rows {
			t.Fatalf("instance %q lost its newest row or kept everything: %+v -> %+v", instance, before[instance], got)
		}
	}
	if got := after["solo"]; got.rows != before["solo"].rows {
		t.Fatalf("single-row instance pruned: %+v -> %+v", before["solo"], got)
	}
	for owner, data := range cached {
		got, refreshed, err := d.ProjectsCache(t.Context(), owner)
		if err != nil || string(got) != string(data) || !refreshed.Equal(at) {
			t.Fatalf("cache row %q: %q %v %v", owner, got, refreshed, err)
		}
	}
	if projects, err := d.Projects(t.Context(), "owner"); err != nil || len(projects) != 1 {
		t.Fatalf("projects after prune: %+v %v", projects, err)
	}

	// A fresh content commit still raises the watermark past the trusted one.
	outboxCommit(t, d, "foreign", "session-new", 999)
	if v, err := d.ProjectVersion(t.Context(), "other"); err != nil || v <= versions["other"] {
		t.Fatalf("fresh commit did not invalidate other: %d %v", v, err)
	}
	if v, err := d.ProjectVersion(t.Context(), "owner"); err != nil || v != versions["owner"] {
		t.Fatalf("foreign commit leaked into owner watermark: %d != %d (%v)", v, versions["owner"], err)
	}
}

// TestOutboxPruneStatementBudget bounds rows per statement and pass: one call
// with batch=N, maxBatches=1 removes exactly N of the prunable backlog, and
// the instance watermark survives every statement.
func TestOutboxPruneStatementBudget(t *testing.T) {
	d := openTestDB(t)
	for n := 1; n <= 30; n++ {
		outboxCommit(t, d, "first", fmt.Sprintf("session-%d", n), int64(n))
	}
	version, err := d.ProjectVersion(t.Context(), "owner")
	if err != nil || version == 0 {
		t.Fatalf("version: %d %v", version, err)
	}
	for _, pass := range []struct{ batches, want int }{{1, 7}, {2, 14}, {2, 8}} {
		deleted, err := d.pruneChangeOutbox(t.Context(), 7, pass.batches)
		if err != nil || deleted != int64(pass.want) {
			t.Fatalf("pass %+v deleted %d (%v)", pass, deleted, err)
		}
		if v, err := d.ProjectVersion(t.Context(), "owner"); err != nil || v != version {
			t.Fatalf("watermark after pass %+v: %d != %d (%v)", pass, v, version, err)
		}
	}
	var left int
	if err := d.db.QueryRowContext(t.Context(), `SELECT count(*) FROM change_outbox`).Scan(&left); err != nil || left != 1 {
		t.Fatalf("rows after backlog drained: %d %v", left, err)
	}
	if deleted, err := d.pruneChangeOutbox(t.Context(), 7, 4); err != nil || deleted != 0 {
		t.Fatalf("drained prune: %d %v", deleted, err)
	}
}

// TestOutboxPruneNoopWithoutHistory covers the undefined-horizon shapes: an
// empty outbox and a single row per instance never delete anything.
func TestOutboxPruneNoopWithoutHistory(t *testing.T) {
	d := openTestDB(t)
	if deleted, err := d.PruneChangeOutbox(t.Context()); err != nil || deleted != 0 {
		t.Fatalf("empty outbox: %d %v", deleted, err)
	}
	register(t, d, "second")
	outboxCommit(t, d, "first", "session", 10)
	outboxCommit(t, d, "second", "session", 10)
	versions := map[string]int64{}
	for _, instance := range []string{"first", "second"} {
		var top int64
		if err := d.db.QueryRowContext(t.Context(), `SELECT max(sequence) FROM change_outbox WHERE instance_id=?`, instance).Scan(&top); err != nil {
			t.Fatal(err)
		}
		versions[instance] = top
	}
	if deleted, err := d.PruneChangeOutbox(t.Context()); err != nil || deleted != 0 {
		t.Fatalf("single-row instances: %d %v", deleted, err)
	}
	if v, err := d.ProjectVersion(t.Context(), "owner"); err != nil || v != versions["second"] {
		t.Fatalf("watermark after noop prune: %d != %d (%v)", v, versions["second"], err)
	}
}
