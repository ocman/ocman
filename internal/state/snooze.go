package state

import (
	"context"
	"database/sql"
	"fmt"
	"math"
	"time"
)

func migrateSnooze(tx *sql.Tx) error {
	var exists bool
	if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE type='table' AND name='archived_session')`).Scan(&exists); err != nil || !exists {
		return err
	}
	return addColumnIfMissing(tx, "archived_session", "snoozed_until", "INTEGER NOT NULL DEFAULT 0")
}

// migrateSnoozedSessionIndex keeps snooze reads proportional to the few active
// snoozes: they share archived_session with every archive ever made.
func migrateSnoozedSessionIndex(tx *sql.Tx) error {
	var exists bool
	if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE type='table' AND name='archived_session')`).Scan(&exists); err != nil || !exists {
		return err
	}
	_, err := tx.Exec(`CREATE INDEX IF NOT EXISTS archived_session_snoozed_idx
		ON archived_session (snoozed_until, platform, session_id) WHERE snoozed_until > 0`)
	return err
}

// SnoozeSession hides a conversation until the hub-clock deadline. Activity
// and opening cannot resurface it early; explicitly archiving it cancels snooze.
func (d *DB) SnoozeSession(ctx context.Context, platform, sessionID string, until int64) error {
	ctx, release := d.WorktreeActivity(ctx, SessionScope(sessionID))
	defer release()
	if until <= time.Now().UnixMilli() {
		return fmt.Errorf("snooze time must be in the future")
	}
	_, err := d.db.ExecContext(ctx, `INSERT INTO archived_session
		(platform, session_id, session_time_updated, archived_at, snoozed_until)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(platform, session_id) DO UPDATE SET
			session_time_updated = excluded.session_time_updated,
			archived_at = excluded.archived_at, snoozed_until = excluded.snoozed_until`,
		platform, sessionID, int64(math.MaxInt64), time.Now().UnixMilli(), until)
	return err
}

// SnoozedSessions returns deadlines keyed by owner-qualified session identity.
func (d *DB) SnoozedSessions(ctx context.Context) (map[Key]int64, error) {
	return queryMap(ctx, d.reader(), func(s rowScanner) (Key, int64, error) {
		var key Key
		var until int64
		err := s.Scan(&key.Platform, &key.SessionID, &until)
		return key, until, err
	}, `SELECT platform, session_id, snoozed_until FROM archived_session WHERE snoozed_until > 0`)
}

// WakeSnoozedSessions atomically removes due archives and protects the woken
// sessions from inactivity-based auto-archive. Deadlines survive restarts.
func (d *DB) WakeSnoozedSessions(ctx context.Context, now int64) ([]Key, error) {
	ctx, release := d.WorktreeActivity(ctx, WorktreeScope{})
	defer release()
	return withTxResult(ctx, d.db, func(tx *sql.Tx) ([]Key, error) {
		keys, err := queryAll(ctx, tx, func(s rowScanner) (Key, error) {
			var key Key
			err := s.Scan(&key.Platform, &key.SessionID)
			return key, err
		}, `DELETE FROM archived_session
			WHERE snoozed_until > 0 AND snoozed_until <= ? RETURNING platform, session_id`, now)
		if err != nil {
			return nil, err
		}
		for _, key := range keys {
			if _, err := tx.ExecContext(ctx, `INSERT INTO unarchived_entity
				(kind, remote_id, entity_key, unarchived_at) VALUES ('session', 'local', ?, ?)
				ON CONFLICT(kind, remote_id, entity_key) DO UPDATE SET unarchived_at = excluded.unarchived_at`,
				sessionKey(key.Platform, key.SessionID), now); err != nil {
				return nil, err
			}
		}
		return keys, nil
	})
}
