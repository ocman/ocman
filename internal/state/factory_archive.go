package state

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
)

// FactorySessions maps each session a Factory attempt ran in to that attempt's
// ID, so the session list can tag Factory sessions without the Epic payload.
// Callers that know which sessions they will ask about use FactorySessionsFor;
// this full map serves whole-inventory reads such as startup provenance
// migration. The newest attempt wins per session, id breaking created_at ties
// — the precedence the previous `ORDER BY created_at, id` scan produced, made
// explicit.
// factorySessionsSQL streams every linked attempt (the full overlay
// inventory); plan tests assert it reads through the overlay index.
const factorySessionsSQL = `SELECT session_platform, session_id, id, created_at
	FROM factory_attempt WHERE session_id <> ''`

func (d *DB) FactorySessions(ctx context.Context) (map[Key]string, error) {
	rows, err := d.db.QueryContext(ctx, factorySessionsSQL)
	if err != nil {
		return nil, fmt.Errorf("listing Factory sessions: %w", err)
	}
	defer rows.Close()
	type overlayWinner struct {
		attemptID string
		createdAt int64
	}
	sessions := make(map[Key]string)
	newest := make(map[Key]overlayWinner)
	for rows.Next() {
		var key Key
		var attempt overlayWinner
		if err := rows.Scan(&key.Platform, &key.SessionID, &attempt.attemptID, &attempt.createdAt); err != nil {
			return nil, fmt.Errorf("scanning Factory session: %w", err)
		}
		if prev, ok := newest[key]; ok && (prev.createdAt > attempt.createdAt || (prev.createdAt == attempt.createdAt && prev.attemptID >= attempt.attemptID)) {
			continue
		}
		newest[key] = attempt
		sessions[key] = attempt.attemptID
	}
	return sessions, rows.Err()
}

// factorySessionsForSQL selects the winning attempt per requested identity
// inside SQLite: the partial overlay index seeks the identity and its key
// order ends in id, so the backward walk stops at the exact winner (newest
// created_at, then higher id) and the outer rowid join reads that one row.
const factorySessionsForSQL = `SELECT a.session_platform, a.session_id, a.id
	FROM json_each(?) k CROSS JOIN factory_attempt a ON a.rowid = (
		SELECT b.rowid FROM factory_attempt b
		WHERE b.session_platform = json_extract(k.value,'$.Platform') AND b.session_id = json_extract(k.value,'$.SessionID')
		AND b.session_id <> ''
		ORDER BY b.created_at DESC, b.id DESC LIMIT 1)`

// FactorySessionsFor maps the requested session identities to attempt IDs,
// seeking each through factory_attempt_session_overlay_idx instead of reading
// retained history. The result is the FactorySessions map restricted to keys,
// including the parent identities callers probe as a fallback, so tag values
// match the full-map read exactly.
func (d *DB) FactorySessionsFor(ctx context.Context, keys []Key) (map[Key]string, error) {
	sessions := make(map[Key]string, len(keys))
	if len(keys) == 0 {
		return sessions, nil
	}
	raw, err := json.Marshal(keys)
	if err != nil {
		return nil, err
	}
	return d.scanFactorySessions(ctx, factorySessionsForSQL, string(raw))
}

func (d *DB) scanFactorySessions(ctx context.Context, query string, args ...any) (map[Key]string, error) {
	rows, err := d.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("listing Factory sessions: %w", err)
	}
	defer rows.Close()
	sessions := make(map[Key]string)
	for rows.Next() {
		var key Key
		var attemptID string
		if err := rows.Scan(&key.Platform, &key.SessionID, &attemptID); err != nil {
			return nil, fmt.Errorf("scanning Factory session: %w", err)
		}
		sessions[key] = attemptID
	}
	return sessions, rows.Err()
}

// archiveFactorySessionsTx archives the sessions of the Factory attempts
// matched by where (a predicate over factory_attempt). The stored update time
// is MaxInt64 so an agent's trailing reply cannot auto-unarchive the session.
func archiveFactorySessionsTx(ctx context.Context, tx *sql.Tx, now int64, where string, args ...any) error {
	selected := `SELECT session_platform, session_id FROM factory_attempt WHERE session_id <> '' AND (` + where + `)`
	if _, err := tx.ExecContext(ctx, `INSERT INTO archived_session (platform, session_id, session_time_updated, archived_at)
		SELECT session_platform, session_id, 9223372036854775807, ? FROM (`+selected+`) WHERE true
		ON CONFLICT(platform, session_id) DO UPDATE SET session_time_updated = excluded.session_time_updated, archived_at = excluded.archived_at, snoozed_until = 0`,
		append([]any{now}, args...)...); err != nil {
		return fmt.Errorf("archiving Factory sessions: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM unarchived_entity WHERE kind = 'session' AND remote_id = 'local'
		AND entity_key IN (SELECT session_platform || char(0) || session_id FROM (`+selected+`))`, args...); err != nil {
		return fmt.Errorf("clearing Factory session unarchive: %w", err)
	}
	return nil
}
