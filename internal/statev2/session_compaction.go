package statev2

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/ocman/ocman/internal/sessioncompaction"
)

const sessionCompactionSchema = `
CREATE TABLE IF NOT EXISTS session_compaction (
 instance_id TEXT NOT NULL REFERENCES instance(id),
 native_id TEXT NOT NULL, compaction_id TEXT NOT NULL,
 inserted_at INTEGER NOT NULL, observed_at INTEGER NOT NULL, body TEXT NOT NULL,
 PRIMARY KEY(instance_id, native_id, compaction_id)
) WITHOUT ROWID;`

type storedCompaction struct {
	sessioncompaction.Entry
	Meta json.RawMessage `json:"meta,omitempty"`
}

func (d *DB) RecordCompaction(ctx context.Context, instanceID, sessionID string, p sessioncompaction.Patch) error {
	if sessionID == "" || p.ID == "" || p.ObservedAt <= 0 {
		return fmt.Errorf("invalid compaction identity or observation time")
	}
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	e := storedCompaction{Entry: sessioncompaction.Entry{ID: p.ID, At: p.ObservedAt / 1e6, Status: "in_progress"}}
	var previous []byte
	var last int64
	err = tx.QueryRowContext(ctx, `SELECT observed_at,body FROM session_compaction_entry
 WHERE instance_id=? AND session_id=? AND compaction_id=?`, instanceID, sessionID, p.ID).Scan(&last, &previous)
	switch {
	case errors.Is(err, sql.ErrNoRows):
	case err != nil:
		return err
	case p.ObservedAt <= last:
		return nil
	default:
		if err := json.Unmarshal(previous, &e); err != nil {
			return err
		}
	}
	if err := applyCompaction(&e, p); err != nil {
		return err
	}
	body, err := json.Marshal(e)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO session_compaction_entry VALUES(?,?,?,?,?,?)
 ON CONFLICT(instance_id,session_id,compaction_id) DO UPDATE SET observed_at=excluded.observed_at,body=excluded.body`, instanceID, sessionID, p.ID, p.ObservedAt, p.ObservedAt, string(body)); err != nil {
		return err
	}
	return tx.Commit()
}

func applyCompaction(e *storedCompaction, p sessioncompaction.Patch) error {
	if p.Status != "" {
		e.Status = p.Status
	}
	if p.Summary != nil {
		if err := json.Unmarshal(p.Summary, &e.Summary); err != nil {
			return err
		}
	}
	if p.Chunk != nil {
		n := len(p.Chunk)
		for _, chunk := range e.Summary {
			n += len(chunk)
		}
		if n <= 512<<10 && len(e.Summary) < 4096 {
			e.Summary = append(e.Summary, p.Chunk)
		}
	}
	if p.Error != nil {
		e.Error = ""
		if err := json.Unmarshal(p.Error, &e.Error); err != nil {
			return err
		}
	}
	if p.Meta != nil {
		e.Meta = p.Meta
	}
	return nil
}

func (d *DB) SessionCompactions(ctx context.Context, instanceID, sessionID string) ([]sessioncompaction.Entry, error) {
	// This is supplemental data on the conversation response. Reserve at most
	// 512 KiB for the newest entries so older summaries cannot strand message paging.
	const maxBytes = 512 << 10
	rows, err := d.reader().QueryContext(ctx, `SELECT body FROM session_compaction_entry WHERE instance_id=? AND session_id=? ORDER BY inserted_at DESC,compaction_id DESC LIMIT 128`, instanceID, sessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var entries []sessioncompaction.Entry
	bytes := 2
	for rows.Next() {
		var body []byte
		var e sessioncompaction.Entry
		if err := rows.Scan(&body); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(body, &e); err != nil {
			return nil, err
		}
		// Storage metadata isn't part of the public projection.
		public, err := json.Marshal(e)
		if err != nil {
			return nil, err
		}
		if len(entries) == 0 && bytes+len(public)+1 > maxBytes {
			e.Summary, e.Error = nil, ""
			public, err = json.Marshal(e)
			if err != nil {
				return nil, err
			}
		}
		if bytes+len(public)+1 > maxBytes {
			break
		}
		bytes += len(public) + 1
		entries = append(entries, e)
	}
	slices.Reverse(entries)
	return entries, rows.Err()
}
