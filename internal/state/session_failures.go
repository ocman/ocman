package state

import (
	"context"
	"database/sql"

	"github.com/ocman/ocman/internal/sessionfailure"
)

func migrateTurnFailures(tx *sql.Tx) error {
	_, err := tx.Exec(`CREATE TABLE IF NOT EXISTS session_turn_failure (
		platform TEXT NOT NULL, session_id TEXT NOT NULL, event_id TEXT NOT NULL,
		occurred_at INTEGER NOT NULL, name TEXT NOT NULL, message TEXT NOT NULL, status_code INTEGER NOT NULL,
		PRIMARY KEY(platform, session_id, event_id)
	);
	CREATE INDEX IF NOT EXISTS session_turn_failure_time ON session_turn_failure(platform, session_id, occurred_at)`)
	return err
}

func (d *DB) RecordTurnFailure(ctx context.Context, platform string, f sessionfailure.Failure) (bool, error) {
	r, err := d.db.ExecContext(ctx, `INSERT INTO session_turn_failure VALUES(?,?,?,?,?,?,?)
		ON CONFLICT(platform, session_id, event_id) DO NOTHING`, platform, f.SessionID, f.EventID, f.OccurredAt, f.Name, f.Message, f.StatusCode)
	if err != nil {
		return false, err
	}
	n, err := r.RowsAffected()
	return n != 0, err
}

func (d *DB) TurnFailures(ctx context.Context, platform, id string, after int64) ([]sessionfailure.Failure, error) {
	rows, err := d.reader().QueryContext(ctx, `SELECT event_id, occurred_at, name, message, status_code FROM session_turn_failure
		WHERE platform=? AND session_id=? AND occurred_at>=? ORDER BY occurred_at,event_id`, platform, id, after)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []sessionfailure.Failure
	for rows.Next() {
		f := sessionfailure.Failure{SessionID: id}
		if err := rows.Scan(&f.EventID, &f.OccurredAt, &f.Name, &f.Message, &f.StatusCode); err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}
