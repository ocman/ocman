package state

import (
	"context"
	"database/sql"
	"fmt"
)

func migratePendingShareAppend(tx *sql.Tx) error {
	var exists bool
	if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE type='table' AND name='share_link')`).Scan(&exists); err != nil || !exists {
		return err
	}
	if err := addColumnIfMissing(tx, "share_link", "relay_pending_append", "BLOB"); err != nil {
		return err
	}
	if err := addColumnIfMissing(tx, "share_link", "relay_turn_cursor", "TEXT NOT NULL DEFAULT ''"); err != nil {
		return err
	}
	if err := addColumnIfMissing(tx, "share_link", "relay_turn_cutoff", "INTEGER NOT NULL DEFAULT 0"); err != nil {
		return err
	}
	// Legacy remote links start following new turns rather than publishing older omissions.
	_, err := tx.Exec(`UPDATE share_link SET relay_turn_cutoff = CAST(unixepoch('subsec') * 1000 AS INTEGER) WHERE platform LIKE 'r-%:%' AND revoked_at IS NULL AND relay_turn_cutoff=0`)
	return err
}

func migrateOwnerShareBaseline(tx *sql.Tx) error {
	exists, err := tableHasColumn(tx, "share_link", "relay_turn_cutoff")
	if err != nil || !exists {
		return err
	}
	// Retain the legacy column as a marker only; no clock value is read.
	_, err = tx.Exec(`UPDATE share_link SET relay_turn_cutoff=-1 WHERE relay_turn_cutoff>0`)
	return err
}

// PendingShareAppend reads the sealed batch starting at the next sequence.
func (d *DB) PendingShareAppend(ctx context.Context, token string) ([]byte, error) {
	var batch []byte
	err := d.db.QueryRowContext(ctx, `SELECT relay_pending_append FROM share_link WHERE token=? AND revoked_at IS NULL`, token).Scan(&batch)
	return batch, err
}

// StageShareAppend stores the exact bytes before any network write. An
// unexpected cursor or an already-staged batch must never be overwritten.
func (d *DB) StageShareAppend(ctx context.Context, token string, previous int64, batch []byte) error {
	res, err := d.db.ExecContext(ctx, `UPDATE share_link SET relay_pending_append=? WHERE token=? AND relay_last_seq=? AND relay_pending_append IS NULL AND revoked_at IS NULL`, batch, token, previous)
	return checkShareAppendUpdate(res, err)
}

// CommitShareAppend advances the relay cursor and clears the batch together.
func (d *DB) CommitShareAppend(ctx context.Context, token string, previous, last int64, turnCursor string) error {
	res, err := d.db.ExecContext(ctx, `UPDATE share_link SET relay_last_seq=?, relay_turn_cursor=?, relay_pending_append=NULL WHERE token=? AND relay_last_seq=? AND relay_pending_append IS NOT NULL AND revoked_at IS NULL`, last, turnCursor, token, previous)
	return checkShareAppendUpdate(res, err)
}

func checkShareAppendUpdate(res sql.Result, err error) error {
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err == nil && n != 1 {
		return fmt.Errorf("active share append cursor changed")
	}
	return err
}
