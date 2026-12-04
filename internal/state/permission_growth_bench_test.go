package state

import (
	"fmt"
	"testing"
	"time"
)

// benchmarkGrowthFixture seeds a live-shaped permission-growth table: 60k
// terminal lifecycle rows spread over two years (a 30-day window holds a few
// thousand), each with a matching resolved question wait, then ANALYZE so the
// planner sees the distribution.
func benchmarkGrowthFixture(b *testing.B, d *DB, rows int) {
	b.Helper()
	ctx := b.Context()
	now := time.Now().UnixMilli()
	const span = int64(730 * 24 * time.Hour / time.Millisecond)
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		b.Fatal(err)
	}
	lifecycle, err := tx.PrepareContext(ctx, `INSERT INTO permission_lifecycle
		(platform, session_id, permission_id, directory, project_root, requested_at, resolved_at, resolution)
		VALUES (?, ?, ?, ?, ?, ?, ?, 'user-once')`)
	if err != nil {
		b.Fatal(err)
	}
	waits, err := tx.PrepareContext(ctx, `INSERT INTO agent_user_wait (platform, session_id, kind, request_id, started_at, resolved_at)
		VALUES (?, ?, 'question', ?, ?, ?)`)
	if err != nil {
		b.Fatal(err)
	}
	for i := range rows {
		requested := now - span + span*int64(i)/int64(rows)
		session := fmt.Sprintf("s%d", i%4000)
		if _, err := lifecycle.Exec("opencode", session, fmt.Sprintf("p%d", i), "/repo", "/repo", requested, requested+30_000); err != nil {
			b.Fatal(err)
		}
		if _, err := waits.Exec("opencode", session, fmt.Sprintf("q%d", i), requested, requested+20_000); err != nil {
			b.Fatal(err)
		}
	}
	if err := lifecycle.Close(); err != nil {
		b.Fatal(err)
	}
	if err := waits.Close(); err != nil {
		b.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		b.Fatal(err)
	}
	if _, err := d.db.ExecContext(ctx, `ANALYZE`); err != nil {
		b.Fatal(err)
	}
}

func growthWindowStart() int64 { return time.Now().Add(-30 * 24 * time.Hour).UnixMilli() }

// BenchmarkPermissionGrowthReads measures the dashboard reads over a fixture
// whose lifecycle and wait tables scale with usage. Run against base and this
// revision; the platform indexes bound the waits plans without changing
// row counts, and the read cost no longer degrades with cross-platform
// retention or planner drift.
func BenchmarkPermissionGrowthReads(b *testing.B) {
	b.Run("stats-30d", func(b *testing.B) {
		d := benchmarkGrowthDB(b)
		since := growthWindowStart()
		for b.Loop() {
			stats, err := d.PermissionApprovalStats(b.Context(), since, "")
			if err != nil || stats.EligibleRequests == 0 {
				b.Fatalf("stats = %+v, %v", stats, err)
			}
		}
	})
	b.Run("waits-30d", func(b *testing.B) {
		d := benchmarkGrowthDB(b)
		since, until := growthWindowStart(), time.Now().Add(time.Hour).UnixMilli()
		for b.Loop() {
			waits, err := d.AgentUserWaits(b.Context(), "opencode", since, until)
			if err != nil || len(waits) == 0 {
				b.Fatalf("waits = %d, %v", len(waits), err)
			}
		}
	})
}

func benchmarkGrowthDB(b *testing.B) *DB {
	b.Helper()
	d := openTestStateDB(b)
	benchmarkGrowthFixture(b, d, 60_000)
	return d
}
