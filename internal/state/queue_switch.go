package state

import (
	"context"
	"database/sql"
	"errors"
)

func migrateQueueSwitch(tx *sql.Tx) error {
	// Partial legacy databases may omit the queue entirely.
	var exists bool
	if err := tx.QueryRow(`SELECT EXISTS (SELECT 1 FROM sqlite_master WHERE type='table' AND name='queued_message')`).Scan(&exists); err != nil || !exists {
		return err
	}
	return addColumnIfMissing(tx, "queued_message", "switch_to", "TEXT NOT NULL DEFAULT ''")
}

// Reuse only an exact staged copy. If the user removed the uncertain row,
// resume behind earlier native transfers, still ahead of Ocman's old queue.
func nativeStagePosition(ctx context.Context, tx *sql.Tx, m QueuedMessage, after string) (string, bool, error) {
	var match bool
	err := tx.QueryRowContext(ctx, `SELECT blocked AND platform=? AND session_id=? AND text=? AND created_at=? AND last_error=? FROM queued_message WHERE id=?`, m.Platform, m.SessionID, m.Text, m.CreatedAt, m.LastError, m.ID).Scan(&match)
	if err == nil {
		if !match {
			return "", false, errors.New("native queue entry changed during handoff")
		}
		return after, true, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return "", false, err
	}
	if after == "" {
		err = tx.QueryRowContext(ctx, `SELECT id FROM queued_message WHERE platform=? AND session_id=? AND id GLOB 'qn_*' ORDER BY position DESC LIMIT 1`, m.Platform, m.SessionID).Scan(&after)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return "", false, err
		}
	}
	return after, false, nil
}

// ReleaseNativeCopy makes a staged follow-up drainable only after its owner
// acknowledged cancellation. A crash before this write leaves a visible copy.
func (d *DB) ReleaseNativeCopy(ctx context.Context, id string) error {
	_, err := d.db.ExecContext(ctx, `UPDATE queued_message SET blocked=0,last_error='' WHERE id=?`, id)
	return err
}

// ClaimSwitchTx prevents an uncertain first send from being replayed after a
// crash. The switch and its receipt must move together, or neither moves.
func ClaimSwitchTx(ctx context.Context, tx *sql.Tx, id string, src Key, target string) error {
	if id == "" {
		return nil
	}
	var claimed string
	return tx.QueryRowContext(ctx, `UPDATE queued_message SET blocked=1,last_error='Switch committed. Check delivery before resending.'
 WHERE id=? AND switch_to=? AND id=(SELECT id FROM queued_message WHERE platform=? AND session_id=? AND blocked=0 ORDER BY position LIMIT 1) RETURNING id`, id, target, src.Platform, src.SessionID).Scan(&claimed)
}
