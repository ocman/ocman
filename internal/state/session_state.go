package state

import (
	"context"
	"database/sql"
	"fmt"
)

// SingleSessionState holds the user-state overlays for one session, fetched
// via indexed primary-key lookups instead of scanning entire state tables.
type SingleSessionState struct {
	Archived           bool
	ArchivedAtUpdate   int64
	SnoozedUntil       int64
	HasSeen            bool
	Seen               SeenSessionState
	Pinned             bool
	PinnedAt           int64
	ProjectArchived    bool
	ProjectArchivedAt  int64
}

// SessionStateFor loads archive, snooze, seen, pin, and project-archive state
// for a single session in one indexed query on the read pool.
func (d *DB) SessionStateFor(ctx context.Context, platform, sessionID string, project ProjectKey) (SingleSessionState, error) {
	var (
		archivedAt        sql.NullInt64
		snoozedUntil      sql.NullInt64
		seenUpdated       sql.NullInt64
		seenInterrupted   sql.NullBool
		pinnedAt          sql.NullInt64
		projectArchivedAt sql.NullInt64
	)
	err := d.reader().QueryRowContext(ctx, `
		SELECT
			(SELECT session_time_updated FROM archived_session WHERE platform = ? AND session_id = ?),
			(SELECT snoozed_until FROM archived_session WHERE platform = ? AND session_id = ? AND snoozed_until > 0),
			(SELECT session_time_updated FROM seen_session WHERE platform = ? AND session_id = ?),
			(SELECT interrupted FROM seen_session WHERE platform = ? AND session_id = ?),
			(SELECT pinned_at FROM pinned_session WHERE platform = ? AND session_id = ?),
			(SELECT archived_at FROM archived_project WHERE remote_id = ? AND project_root = ?)
	`,
		platform, sessionID,
		platform, sessionID,
		platform, sessionID,
		platform, sessionID,
		platform, sessionID,
		NormalizeRemoteID(project.RemoteID), project.Root,
	).Scan(&archivedAt, &snoozedUntil, &seenUpdated, &seenInterrupted, &pinnedAt, &projectArchivedAt)
	if err != nil {
		return SingleSessionState{}, fmt.Errorf("reading single session state: %w", err)
	}

	out := SingleSessionState{
		Archived:          archivedAt.Valid,
		ArchivedAtUpdate:  archivedAt.Int64,
		SnoozedUntil:      snoozedUntil.Int64,
		HasSeen:           seenUpdated.Valid,
		Seen:              SeenSessionState{TimeUpdated: seenUpdated.Int64, Interrupted: seenInterrupted.Bool},
		Pinned:            pinnedAt.Valid,
		PinnedAt:          pinnedAt.Int64,
		ProjectArchived:   projectArchivedAt.Valid,
		ProjectArchivedAt: projectArchivedAt.Int64,
	}
	return out, nil
}
