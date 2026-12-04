package statev2

import (
	"fmt"
	"testing"
)

// seedOutboxFixture appends outbox rows interleaved across owners, the shape
// stream batches and ingest produce, without paying content projection costs
// that the watermark read does not scale with. Every instance keeps a top
// row, so the fixture stays prune-stable. Owner-0 is pinned at about a tenth
// of the fixture: the idle-owner shape that makes the old scan-desc watermark
// read walk every newer interleaved row.
func seedOutboxFixture(b *testing.B, d *DB, owners, instancesPerOwner, rows int) {
	b.Helper()
	instances := make([]string, 0, owners*instancesPerOwner)
	for o := range owners {
		for i := range instancesPerOwner {
			id := fmt.Sprintf("instance-%d-%d", o, i)
			if err := d.RegisterInstance(b.Context(), Instance{ID: id, OwnerID: fmt.Sprintf("owner-%d", o), Platform: "test", SourceKey: id}); err != nil {
				b.Fatal(err)
			}
			instances = append(instances, id)
		}
	}
	rest := instances[instancesPerOwner:]
	tx, err := d.db.BeginTx(b.Context(), nil)
	if err != nil {
		b.Fatal(err)
	}
	for r := range rows {
		instance := rest[r%len(rest)]
		if r < rows/10 {
			instance = instances[r%len(instances)]
		}
		if _, err := tx.ExecContext(b.Context(), `INSERT INTO change_outbox(instance_id,session_id,revision,kind) VALUES(?,?,?,'updated')`,
			instance, "session", r); err != nil {
			b.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		b.Fatal(err)
	}
}

// BenchmarkProjectVersionRead measures the owner watermark read on an
// interleaved multi-owner outbox for an owner whose own traffic stopped.
// The read must stay instance-sized, not traffic-sized.
func BenchmarkProjectVersionRead(b *testing.B) {
	for _, rows := range []int{50_000, 200_000} {
		b.Run(fmt.Sprint(rows), func(b *testing.B) {
			d, err := Open(b.TempDir() + "/conversation.db")
			if err != nil {
				b.Fatal(err)
			}
			defer d.Close()
			seedOutboxFixture(b, d, 8, 4, rows)
			b.ResetTimer()
			for b.Loop() {
				if _, err := d.ProjectVersion(b.Context(), "owner-0"); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// BenchmarkOutboxPrune measures one full drain pass from a fixture where
// every instance has been rewritten many times, at production budgets, and
// the caught-up pass a running server pays every interval.
func BenchmarkOutboxPrune(b *testing.B) {
	for _, rows := range []int{50_000, 200_000} {
		b.Run(fmt.Sprint(rows, "-drain"), func(b *testing.B) {
			d, err := Open(b.TempDir() + "/conversation.db")
			if err != nil {
				b.Fatal(err)
			}
			defer d.Close()
			seedOutboxFixture(b, d, 8, 4, rows)
			b.ReportMetric(float64(rows-32), "prunable")
			b.ResetTimer()
			for b.Loop() {
				// Full catch-up; a single scheduled pass removes the
				// per-pass budget and the rest follows pass by pass.
				if _, err := d.pruneChangeOutbox(b.Context(), outboxPruneBatch, 1<<20); err != nil {
					b.Fatal(err)
				}
			}
			var left int
			if err := d.db.QueryRowContext(b.Context(), `SELECT count(*) FROM change_outbox`).Scan(&left); err != nil {
				b.Fatal(err)
			}
			if left != 32 {
				b.Fatalf("fixture did not drain to one top row per instance: %d", left)
			}
		})
		b.Run(fmt.Sprint(rows, "-caught-up"), func(b *testing.B) {
			d, err := Open(b.TempDir() + "/conversation.db")
			if err != nil {
				b.Fatal(err)
			}
			defer d.Close()
			seedOutboxFixture(b, d, 8, 4, rows)
			if _, err := d.pruneChangeOutbox(b.Context(), outboxPruneBatch, 1<<20); err != nil {
				b.Fatal(err)
			}
			b.ResetTimer()
			for b.Loop() {
				if _, err := d.PruneChangeOutbox(b.Context()); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
