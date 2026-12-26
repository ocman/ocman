package state

import (
	"context"
	"fmt"
)

// Test-only fixtures. Production reaches these states through richer paths
// (claims, finishes, lifecycle transitions) that tests do not always need.

func (d *DB) UpdateRoutineRun(ctx context.Context, run RoutineRun) error {
	result, err := d.db.ExecContext(ctx, `UPDATE routine_run SET platform = ?, session_id = ?, state = ?, error = ?,
		started_at = CASE WHEN ? = 0 THEN started_at ELSE ? END,
		finished_at = CASE WHEN ? = 0 THEN finished_at ELSE ? END WHERE id = ?`,
		run.Platform, run.SessionID, run.State, run.Error, run.StartedAt, run.StartedAt, run.FinishedAt, run.FinishedAt, run.ID)
	if err != nil {
		return fmt.Errorf("updating routine run: %w", err)
	}
	changed, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if changed == 0 {
		return ErrRoutineRunNotFound
	}
	return nil
}

func (d *DB) CountUnreadInboxItems(ctx context.Context) (int, error) {
	var count int
	if err := d.db.QueryRowContext(ctx, `SELECT count(*) FROM inbox_item WHERE read_at IS NULL AND archived_at IS NULL`).Scan(&count); err != nil {
		return 0, fmt.Errorf("counting unread Inbox items: %w", err)
	}
	return count, nil
}

func (d *DB) BeginSessionReplacementStop(ctx context.Context, platform, root string, baseline map[string]SessionInterruption, startedAt int64, handles ...ReplacementRuntime) error {
	snapshot := ReplacementStopSnapshot{Baseline: baseline, StartedAt: startedAt, AdmissionStartedAt: startedAt}
	if len(handles) > 0 {
		snapshot.Runtime = handles[0]
	}
	return d.BeginSessionReplacementStopSnapshot(ctx, platform, root, snapshot)
}
