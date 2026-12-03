package state

import (
	"context"
	"database/sql"
	"fmt"
)

// Existing rows keep relay_follows_turns=0: links shared before turn
// tracking are not backfilled or resumed.
func migratePendingShareAppend(tx *sql.Tx) error {
	var exists bool
	if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE type='table' AND name='share_link')`).Scan(&exists); err != nil || !exists {
		return err
	}
	for _, column := range []struct{ name, definition string }{
		{"relay_pending_append", "BLOB"},
		{"relay_follows_turns", "INTEGER NOT NULL DEFAULT 0"},
		{"relay_turn_cursor", "TEXT NOT NULL DEFAULT ''"},
		{"relay_turn_cursor_at", "INTEGER NOT NULL DEFAULT 0"},
		{"relay_max_chunk_bytes", "INTEGER NOT NULL DEFAULT 0"},
		{"relay_max_chunks", "INTEGER NOT NULL DEFAULT 0"},
	} {
		if err := addColumnIfMissing(tx, "share_link", column.name, column.definition); err != nil {
			return err
		}
	}
	return nil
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

// CommitShareAppend advances the relay sequence and turn cursor and clears
// the staged batch together.
func (d *DB) CommitShareAppend(ctx context.Context, token string, previous, last int64, cursor string, cursorAt int64) error {
	res, err := d.db.ExecContext(ctx, `UPDATE share_link SET relay_last_seq=?, relay_turn_cursor=?, relay_turn_cursor_at=?, relay_pending_append=NULL
		WHERE token=? AND relay_last_seq=? AND relay_pending_append IS NOT NULL AND revoked_at IS NULL`, last, cursor, cursorAt, token, previous)
	return checkShareAppendUpdate(res, err)
}

// RetireShareAppend abandons a staged batch the relay rejected for size. Its
// sequences are never reused, the turn cursor stays put so the same turns are
// selected again, and later batches use the smaller chunk limit.
func (d *DB) RetireShareAppend(ctx context.Context, token string, previous, last, maxChunkBytes int64) error {
	res, err := d.db.ExecContext(ctx, `UPDATE share_link SET relay_last_seq=?, relay_max_chunk_bytes=?, relay_pending_append=NULL
		WHERE token=? AND relay_last_seq=? AND relay_pending_append IS NOT NULL AND revoked_at IS NULL`, last, maxChunkBytes, token, previous)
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
