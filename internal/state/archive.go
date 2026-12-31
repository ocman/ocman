package state

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"
)

// ProjectRootForDirectory folds a managed worktree path to its project root.
func ProjectRootForDirectory(directory string) string {
	if directory == "" {
		return directory
	}
	cleaned := directory
	if len(cleaned) > 1 && strings.HasSuffix(cleaned, "/") {
		cleaned = cleaned[:len(cleaned)-1]
	}
	parts := strings.Split(cleaned, "/")
	idx := -1
	for i, part := range parts {
		if part == ".worktrees" {
			idx = i
			break
		}
	}
	if idx <= 0 || len(parts) < idx+3 {
		return cleaned
	}
	prefix := strings.Join(parts[:idx], "/")
	if prefix == "" {
		return cleaned
	}
	return prefix + "/" + parts[idx+1]
}

// ArchiveSession records a session as archived at its current update
// timestamp for the given platform.
func (d *DB) ArchiveSession(ctx context.Context, platform, sessionID string, sessionTimeUpdated int64) error {
	ctx, release := d.WorktreeActivity(ctx, SessionScope(sessionID))
	defer release()
	_, err := d.db.ExecContext(ctx, `
		INSERT INTO archived_session (platform, session_id, session_time_updated, archived_at)
		VALUES (?, ?, ?, ?)
		ON CONFLICT(platform, session_id) DO UPDATE SET
			session_time_updated = excluded.session_time_updated,
			archived_at = excluded.archived_at,
			snoozed_until = 0
	`, platform, sessionID, sessionTimeUpdated, time.Now().UnixMilli())
	if err != nil {
		return fmt.Errorf("archiving session: %w", err)
	}
	return d.clearUnarchive(ctx, unarchiveKindSession, LocalRemoteID, sessionKey(platform, sessionID))
}

// AutoArchiveSession inserts an archive without replacing a concurrent manual
// archive or snooze. Manual ArchiveSession intentionally cancels snooze instead.
// The scan cutoff also protects conversations opened or awakened during the scan.
func (d *DB) AutoArchiveSession(ctx context.Context, platform, sessionID string, sessionTimeUpdated, cutoff int64) (bool, error) {
	return d.autoArchive(ctx, platform, sessionID, sessionTimeUpdated, cutoff, false)
}

// AutoArchiveConversation advances an older execution's watermark but never
// lowers a newer explicit archive or overrides a recent restore.
func (d *DB) AutoArchiveConversation(ctx context.Context, platform, sessionID string, sessionTimeUpdated, cutoff int64) (bool, error) {
	return d.autoArchive(ctx, platform, sessionID, sessionTimeUpdated, cutoff, true)
}

func (d *DB) autoArchive(ctx context.Context, platform, sessionID string, sessionTimeUpdated, cutoff int64, advance bool) (bool, error) {
	ctx, release := d.WorktreeActivity(ctx, SessionScope(sessionID))
	defer release()
	result, err := d.db.ExecContext(ctx, `INSERT INTO archived_session
		(platform, session_id, session_time_updated, archived_at) SELECT ?, ?, ?, ?
		WHERE NOT EXISTS (SELECT 1 FROM unarchived_entity
			WHERE kind = 'session' AND remote_id = 'local' AND entity_key = ? AND unarchived_at >= ?)
		ON CONFLICT(platform, session_id) DO UPDATE SET session_time_updated=excluded.session_time_updated, archived_at=excluded.archived_at
		WHERE ? AND archived_session.session_time_updated < excluded.session_time_updated`,
		platform, sessionID, sessionTimeUpdated, time.Now().UnixMilli(), sessionKey(platform, sessionID), cutoff, advance)
	if err != nil {
		return false, fmt.Errorf("auto-archiving session: %w", err)
	}
	n, err := result.RowsAffected()
	return n == 1, err
}

// UnarchiveSession removes a session's archived marker (per platform)
// and records the user's intent so auto-archive does not immediately
// re-hide it.
func (d *DB) UnarchiveSession(ctx context.Context, platform, sessionID string) error {
	ctx, release := d.WorktreeActivity(ctx, SessionScope(sessionID))
	defer release()
	_, err := d.db.ExecContext(ctx,
		`DELETE FROM archived_session WHERE platform = ? AND session_id = ?`,
		platform, sessionID,
	)
	if err != nil {
		return fmt.Errorf("unarchiving session: %w", err)
	}
	return d.recordUnarchive(ctx, unarchiveKindSession, LocalRemoteID, sessionKey(platform, sessionID))
}

// UnarchiveAfterUserMessage restores a session without cancelling a snooze.
// Record the unarchive in the same transaction so a concurrent auto-archive
// scan cannot re-hide the session before its new message appears in history.
func (d *DB) UnarchiveAfterUserMessage(ctx context.Context, platform, sessionID string) (bool, error) {
	ctx, release := d.WorktreeActivity(ctx, SessionScope(sessionID))
	defer release()
	return withTxResult(ctx, d.db, func(tx *sql.Tx) (bool, error) {
		result, err := tx.ExecContext(ctx, `DELETE FROM archived_session
			WHERE platform = ? AND session_id = ? AND snoozed_until = 0`, platform, sessionID)
		if err != nil {
			return false, err
		}
		n, err := result.RowsAffected()
		if err != nil || n == 0 {
			return false, err
		}
		_, err = tx.ExecContext(ctx, recordUnarchiveSQL,
			unarchiveKindSession, LocalRemoteID, sessionKey(platform, sessionID), time.Now().UnixMilli())
		return err == nil, err
	})
}

const (
	unarchiveKindSession = "session"
	unarchiveKindProject = "project"

	// LocalRemoteID is the routing/display sentinel for the machine ocman
	// itself runs on, matching hostsvc's local Host.
	LocalRemoteID = "local"
)

// NormalizeRemoteID maps the "unset" spellings of a host owner to the local
// sentinel, so a project row an adapter never stamped keys the same way as
// one the local host stamped itself.
func NormalizeRemoteID(remoteID string) string {
	if remoteID == "" {
		return LocalRemoteID
	}
	return remoteID
}

// ProjectKey is a project's full identity. The root alone is not one: with
// multi-remote, /home/u/app can exist on the hub and on every attached
// machine, and they are different projects.
type ProjectKey struct {
	RemoteID string
	Root     string
}

// sessionKey packs a (platform, session) pair into one unarchive key.
// Platform ids never contain a NUL, so the pair round-trips unambiguously.
// A session's owning remote is already encoded in its compound platform id
// (`r-<remote>:opencode`), so session rows always carry remote_id 'local'.
func sessionKey(platform, sessionID string) string {
	return platform + "\x00" + sessionID
}

const recordUnarchiveSQL = `
		INSERT INTO unarchived_entity (kind, remote_id, entity_key, unarchived_at)
		VALUES (?, ?, ?, ?)
		ON CONFLICT(kind, remote_id, entity_key) DO UPDATE SET
			unarchived_at = excluded.unarchived_at`

// recordUnarchive stamps when the user last brought an entity back.
func (d *DB) recordUnarchive(ctx context.Context, kind, remoteID, key string) error {
	_, err := d.db.ExecContext(ctx, recordUnarchiveSQL, kind, NormalizeRemoteID(remoteID), key, time.Now().UnixMilli())
	if err != nil {
		return fmt.Errorf("recording unarchive: %w", err)
	}
	return nil
}

// clearUnarchive drops the intent marker. Called when the entity is
// archived again: the newer archive supersedes the older unarchive.
func (d *DB) clearUnarchive(ctx context.Context, kind, remoteID, key string) error {
	_, err := d.db.ExecContext(ctx,
		`DELETE FROM unarchived_entity WHERE kind = ? AND remote_id = ? AND entity_key = ?`,
		kind, NormalizeRemoteID(remoteID), key,
	)
	if err != nil {
		return fmt.Errorf("clearing unarchive: %w", err)
	}
	return nil
}

// SessionsUnarchivedSince returns the sessions the user unarchived at or
// after cutoff. Auto-archive skips them so a deliberate unarchive is not
// undone by the same inactivity that archived the session originally.
func (d *DB) SessionsUnarchivedSince(ctx context.Context, cutoff int64) (map[Key]bool, error) {
	keys, err := d.unarchivedSince(ctx, unarchiveKindSession, cutoff)
	if err != nil {
		return nil, err
	}
	out := make(map[Key]bool, len(keys))
	for key := range keys {
		platform, sessionID, found := strings.Cut(key.Root, "\x00")
		if !found {
			continue
		}
		out[Key{Platform: platform, SessionID: sessionID}] = true
	}
	return out, nil
}

// ProjectsUnarchivedSince returns the projects the user unarchived at or
// after cutoff, keyed by (remoteID, root) so a deliberate unarchive on one
// machine does not shield the same path on another.
func (d *DB) ProjectsUnarchivedSince(ctx context.Context, cutoff int64) (map[ProjectKey]bool, error) {
	return d.unarchivedSince(ctx, unarchiveKindProject, cutoff)
}

func (d *DB) unarchivedSince(ctx context.Context, kind string, cutoff int64) (map[ProjectKey]bool, error) {
	out, err := queryMap(ctx, d.reader(), func(s rowScanner) (ProjectKey, bool, error) {
		var key ProjectKey
		err := s.Scan(&key.RemoteID, &key.Root)
		return key, true, err
	}, `SELECT remote_id, entity_key FROM unarchived_entity WHERE kind = ? AND unarchived_at >= ?`, kind, cutoff)
	if err != nil {
		return nil, fmt.Errorf("listing unarchived entities: %w", err)
	}
	return out, nil
}

// IsSessionArchived checks one platform-scoped identity without loading history.
func (d *DB) IsSessionArchived(ctx context.Context, platform, sessionID string) (bool, error) {
	var archived bool
	err := d.reader().QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM archived_session WHERE platform=? AND session_id=?)`, platform, sessionID).Scan(&archived)
	return archived, err
}

// ArchivedSessions returns every archived session's time_updated,
// keyed by (platform, session-id).
func (d *DB) ArchivedSessions(ctx context.Context) (map[Key]int64, error) {
	archived, err := queryMap(ctx, d.reader(), func(s rowScanner) (Key, int64, error) {
		var key Key
		var sessionTimeUpdated int64
		err := s.Scan(&key.Platform, &key.SessionID, &sessionTimeUpdated)
		return key, sessionTimeUpdated, err
	}, `SELECT platform, session_id, session_time_updated FROM archived_session`)
	if err != nil {
		return nil, fmt.Errorf("listing archived sessions: %w", err)
	}
	return archived, nil
}

// ArchiveProject records a project as archived at the current time. The key
// is (remoteID, folded project root): the same path on another machine is a
// different project and keeps its own state. Re-archiving refreshes
// archived_at so future session activity can auto-unarchive it.
func (d *DB) ArchiveProject(ctx context.Context, remoteID, projectRoot string) error {
	_, err := d.db.ExecContext(ctx, `
		INSERT INTO archived_project (remote_id, project_root, archived_at)
		VALUES (?, ?, ?)
		ON CONFLICT(remote_id, project_root) DO UPDATE SET
			archived_at = excluded.archived_at
	`, NormalizeRemoteID(remoteID), projectRoot, time.Now().UnixMilli())
	if err != nil {
		return fmt.Errorf("archiving project: %w", err)
	}
	return d.clearUnarchive(ctx, unarchiveKindProject, remoteID, projectRoot)
}

// UnarchiveProject removes one host's archived marker for a project and
// records the user's intent so auto-archive does not immediately re-hide it.
func (d *DB) UnarchiveProject(ctx context.Context, remoteID, projectRoot string) error {
	_, err := d.db.ExecContext(ctx,
		`DELETE FROM archived_project WHERE remote_id = ? AND project_root = ?`,
		NormalizeRemoteID(remoteID), projectRoot,
	)
	if err != nil {
		return fmt.Errorf("unarchiving project: %w", err)
	}
	return d.recordUnarchive(ctx, unarchiveKindProject, remoteID, projectRoot)
}

// ArchivedProjects returns every archived project's archived_at time, keyed
// by (remoteID, folded project root).
func (d *DB) ArchivedProjects(ctx context.Context) (map[ProjectKey]int64, error) {
	archived, err := queryMap(ctx, d.reader(), func(s rowScanner) (ProjectKey, int64, error) {
		var key ProjectKey
		var archivedAt int64
		err := s.Scan(&key.RemoteID, &key.Root, &archivedAt)
		return key, archivedAt, err
	}, `SELECT remote_id, project_root, archived_at FROM archived_project`)
	if err != nil {
		return nil, fmt.Errorf("listing archived projects: %w", err)
	}
	return archived, nil
}
