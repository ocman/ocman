package state

import (
	"context"
	"database/sql"
	"errors"
)

func migrateQueueSwitch(tx *sql.Tx) error {
	return addQueueColumn(tx, "switch_to", "TEXT NOT NULL DEFAULT ''")
}

func migrateQueueExpandAsides(tx *sql.Tx) error {
	if err := addQueueColumn(tx, "expand_asides", "INTEGER NOT NULL DEFAULT 0"); err != nil {
		return err
	}
	return redactQueueErrors(tx)
}

// redactQueueErrors drops raw send errors: the queue now shows them to clients.
// Reasons Ocman worded itself stay.
func redactQueueErrors(tx *sql.Tx) error {
	var exists bool
	if err := tx.QueryRow(`SELECT EXISTS (SELECT 1 FROM pragma_table_info('queued_message') WHERE name='last_error')`).Scan(&exists); err != nil || !exists {
		return err
	}
	_, err := tx.Exec(`UPDATE queued_message SET last_error='The message could not be delivered.' WHERE last_error<>''
 AND last_error NOT LIKE 'Switch committed. %' AND last_error NOT LIKE 'Native cancellation unconfirmed. %'`)
	return err
}

func addQueueColumn(tx *sql.Tx, column, definition string) error {
	// Partial legacy databases may omit the queue entirely.
	var exists bool
	if err := tx.QueryRow(`SELECT EXISTS (SELECT 1 FROM sqlite_master WHERE type='table' AND name='queued_message')`).Scan(&exists); err != nil || !exists {
		return err
	}
	return addColumnIfMissing(tx, "queued_message", column, definition)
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
		// An explicit local reorder can split the native run. Never insert a
		// still-native prompt behind an ordinary message in that case.
		err = tx.QueryRowContext(ctx, `WITH held AS (
			SELECT id,position FROM queued_message WHERE platform=? AND session_id=?
		) SELECT id FROM held WHERE id GLOB 'qn_*'
		AND NOT EXISTS (SELECT 1 FROM held earlier WHERE earlier.position < held.position AND earlier.id NOT GLOB 'qn_*')
		ORDER BY position DESC LIMIT 1`, m.Platform, m.SessionID).Scan(&after)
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
