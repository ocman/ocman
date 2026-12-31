package state

import (
	"context"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

// holdsWorktreeLease reports whether ctx carries a lease of this kind.
func (d *DB) holdsWorktreeLease(ctx context.Context, exclusive bool) bool {
	lease, _ := ctx.Value(worktreeLeaseKey{}).(*worktreeLease)
	return lease != nil && lease.active.Load() && (!exclusive || lease.exclusive)
}

func TestWorktreeMaintenanceLeaseAndArchiveRecords(t *testing.T) {
	d, err := Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	ctx, release := d.WorktreeMaintenance(t.Context(), WorktreeScope{})
	nested, done := d.WorktreeActivity(ctx, WorktreeScope{})
	if !d.holdsWorktreeLease(nested, true) {
		t.Fatal("nested activity lost exclusive lease")
	}
	done()
	if err := d.ArchiveSession(ctx, "fake", "s", 100); err != nil {
		t.Fatal(err)
	}
	if err := d.PinSession(ctx, "fake", "s"); err != nil {
		t.Fatal(err)
	}
	if err := d.MarkSessionSeen(ctx, "fake", "s", 100); err != nil {
		t.Fatal(err)
	}
	if err := d.SnoozeSession(ctx, "fake", "snooze", time.Now().Add(time.Hour).UnixMilli()); err != nil {
		t.Fatal(err)
	}
	rows, err := d.ArchivedSessionRecords(ctx)
	if err != nil || len(rows) != 2 {
		t.Fatalf("archive records: %+v %v", rows, err)
	}
	for _, row := range rows {
		if row.ArchivedAt <= 0 || row.Platform != "fake" {
			t.Fatalf("bad record: %+v", row)
		}
		if row.SessionID == "s" && (row.TimeUpdated != 100 || row.SnoozedUntil != 0) {
			t.Fatalf("bad archive: %+v", row)
		}
	}
	for _, tc := range []struct {
		keys []Key
		want int
	}{
		{nil, 0},
		{[]Key{{"fake", "s"}, {"fake", "absent"}, {"other", "s"}}, 1},
		{[]Key{{"fake", "s"}, {"fake", "snooze"}}, 2},
	} {
		some, err := d.ArchivedSessionRecordsFor(ctx, tc.keys)
		if err != nil || len(some) != tc.want {
			t.Fatalf("records for %v: %+v %v", tc.keys, some, err)
		}
		for _, row := range some {
			if !slices.Contains(rows, row) {
				t.Fatalf("keyed record %+v differs from the full read %+v", row, rows)
			}
		}
	}
	started, acquired := make(chan struct{}), make(chan struct{})
	go func() {
		close(started)
		_, finish := d.WorktreeActivity(t.Context(), WorktreeScope{})
		close(acquired)
		finish()
	}()
	<-started
	select {
	case <-acquired:
		t.Fatal("activity crossed cleanup fence")
	default:
	}
	release()
	release() // release is idempotent
	select {
	case <-acquired:
	case <-time.After(time.Second):
		t.Fatal("activity remained blocked")
	}
	if d.holdsWorktreeLease(ctx, false) {
		t.Fatal("escaped context retained a released lease")
	}
	ctx, release = d.WorktreeActivity(ctx, WorktreeScope{})
	if !d.holdsWorktreeLease(ctx, false) || d.holdsWorktreeLease(ctx, true) {
		t.Fatal("activity lease is not shared")
	}
	release()
	if err := d.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := d.ArchivedSessionRecords(context.Background()); err == nil {
		t.Fatal("ignored database read failure")
	}
	if _, err := d.ArchivedSessionRecordsFor(context.Background(), []Key{{"fake", "s"}}); err == nil {
		t.Fatal("ignored keyed database read failure")
	}
}
