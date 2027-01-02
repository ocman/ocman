package pluginsmod

import (
	"context"
	"time"

	log "github.com/sirupsen/logrus"

	"github.com/ocman/ocman/internal/state"
)

// SessionKey is a session under its public identity.
type SessionKey struct{ Platform, Session string }

// StoredSession is what this machine has stored about a conversation's active
// execution: its history and the failures recorded beside it.
type StoredSession struct {
	// Session is the active execution.
	Session string
	// Version changes with every stored change that can affect a completion.
	Version string
	// At is the time of the newest stored activity, in Unix milliseconds.
	At int64
}

// linkedSession is a plugin's session with the result of its last sweep check.
type linkedSession struct {
	SessionKey
	// recent reports a link or receipt within recentSessionWindow.
	recent bool
	// checked is the StoredSession.Version the last check saw, empty when it
	// saw none. settled reports that the check proved nothing was owed.
	checked string
	settled bool
}

// sweepCheckBatch is how many check results one write transaction holds.
const sweepCheckBatch = 500

// ReconcileSessionCompletions records linked sessions' completed turns that
// have no receipt yet. Checking a session reads its lifecycle and perhaps its
// transcript, so the sweep first compares every session's stored version with
// the one its last check saw, in a few queries for all of them.
//
// Every sweep checks recent sessions, sessions whose stored version changed and
// those the previous sweep could not finish, or found running despite a stored
// version, up to maxSessionFastRetries times in a row without a change. The
// first sweep and one every fullSessionSweepInterval also check every session
// that is not proven settled at its current version. A session
// without a stored version, such as one on another machine, is never proven.
// When the versions cannot be read, the sweep checks every session.
func (m *Module) ReconcileSessionCompletions(ctx context.Context) {
	if m.store == nil {
		return
	}
	m.sessionSweepMu.Lock()
	defer m.sessionSweepMu.Unlock()
	now := time.Now()
	full := m.lastFullSessionSweep.IsZero() || now.Sub(m.lastFullSessionSweep) >= fullSessionSweepInterval
	since := now.Add(-recentSessionWindow).UnixMilli()
	sessions, err := m.plugins.linkedSessions(ctx, since)
	if err != nil {
		log.WithError(err).Warn("listing plugin sessions for completion reconciliation")
		return
	}
	if full {
		m.lastFullSessionSweep = now
	}
	// Read before any check, so a change during the sweep differs from the
	// version recorded here and is checked again.
	stored, storedErr := m.storedSessions(ctx, sessions)
	// The sweep is itself the periodic retry, so it schedules no backoff. Only
	// sessions this sweep checked are kept, so the set never outgrows them.
	retry := map[SessionKey]int{}
	var checked []linkedSession
	for _, s := range sessions {
		current, known := stored[s.SessionKey]
		changed := known && s.checked != current.Version
		due := storedErr != nil || full && (!known || !s.settled)
		if !s.recent && !changed && !due && m.retrySessions[s.SessionKey] == 0 {
			continue
		}
		check, err := m.checkSessionCompletion(ctx, s.Platform, s.Session)
		if ctx.Err() != nil {
			return
		}
		// Without a version, a running turn waits for its idle edge or the next
		// full sweep: nothing suggests that its status is stale.
		if check.behind || err != nil || known && check.running {
			tries := m.retrySessions[s.SessionKey] + 1
			if changed {
				tries = 1
			}
			if tries <= maxSessionFastRetries {
				retry[s.SessionKey] = tries
			}
		}
		if !known {
			continue
		}
		// Recent activity is never settled: a failure can still become
		// deliverable, and quota handling can still continue the turn.
		settled := err == nil && check.settled && check.session == current.Session && current.At > 0 && current.At < since
		if !changed && settled == s.settled {
			continue
		}
		s.checked, s.settled = current.Version, settled
		if checked = append(checked, s); len(checked) == sweepCheckBatch {
			m.recordSessionChecks(ctx, checked)
			checked = checked[:0]
		}
	}
	m.recordSessionChecks(ctx, checked)
	m.retrySessions = retry
}

// storedSessions returns the stored version of each session that has one. An
// error means that no version is known, not that the sessions have none.
func (m *Module) storedSessions(ctx context.Context, sessions []linkedSession) (map[SessionKey]StoredSession, error) {
	if m.deps.StoredSessions == nil || len(sessions) == 0 {
		return nil, nil
	}
	keys := make([]SessionKey, len(sessions))
	for i, s := range sessions {
		keys[i] = s.SessionKey
	}
	stored, err := m.deps.StoredSessions(ctx, keys)
	if err != nil {
		log.WithError(err).Warn("reading stored sessions for completion reconciliation")
	}
	return stored, err
}

// recordSessionChecks is best effort: a lost result only repeats the check.
func (m *Module) recordSessionChecks(ctx context.Context, checked []linkedSession) {
	if len(checked) == 0 {
		return
	}
	if err := m.plugins.recordSessionChecks(ctx, checked); err != nil {
		log.WithError(err).Warn("recording plugin session checks")
	}
}

// linkedSessions lists every linked session. One is recent when it was linked,
// or given a receipt, at or after since.
func (d *Store) linkedSessions(ctx context.Context, since int64) ([]linkedSession, error) {
	rows, err := d.read.QueryContext(ctx, `SELECT platform_id,session_id,checked_state,settled,
		created_at>=?1 OR EXISTS (SELECT 1 FROM plugin_session_outbox o
			WHERE o.plugin_id=s.plugin_id AND o.platform_id=s.platform_id AND o.session_id=s.session_id
			  AND o.updated_at>=?1)
		FROM plugin_session s`, since)
	if err != nil {
		return nil, state.ErrPluginState
	}
	defer rows.Close()
	var sessions []linkedSession
	for rows.Next() {
		var s linkedSession
		if err := rows.Scan(&s.Platform, &s.Session, &s.checked, &s.settled, &s.recent); err != nil {
			return nil, state.ErrPluginState
		}
		sessions = append(sessions, s)
	}
	if rows.Err() != nil {
		return nil, state.ErrPluginState
	}
	return sessions, nil
}

func (d *Store) recordSessionChecks(ctx context.Context, checked []linkedSession) error {
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	stmt, err := tx.PrepareContext(ctx, `UPDATE plugin_session SET checked_state=?,settled=? WHERE platform_id=? AND session_id=?`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, s := range checked {
		if _, err := stmt.ExecContext(ctx, s.checked, s.settled, s.Platform, s.Session); err != nil {
			return err
		}
	}
	return tx.Commit()
}
