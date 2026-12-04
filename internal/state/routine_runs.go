package state

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

const routineRunColumns = `id, routine_id, routine_updated_at, routine_name, prompt, directory, remote_id, agent, model, session_mode, target_session_id, trigger,
	platform, session_id, state, error, occurrence_at, created_at, started_at, finished_at, archive_session_after_success, notify_on_success, worktree, cleanup_worktree, worktree_path`

func scanRoutineRun(row rowScanner) (RoutineRun, error) {
	var run RoutineRun
	err := row.Scan(&run.ID, &run.RoutineID, &run.RoutineUpdatedAt, &run.RoutineName, &run.Prompt, &run.Directory, &run.RemoteID,
		&run.Agent, &run.Model, &run.SessionMode, &run.TargetSessionID, &run.Trigger, &run.Platform, &run.SessionID, &run.State, &run.Error, &run.OccurrenceAt,
		&run.CreatedAt, &run.StartedAt, &run.FinishedAt, &run.ArchiveSessionAfterSuccess, &run.NotifyOnSuccess, &run.Worktree, &run.CleanupWorktree, &run.WorktreePath)
	return run, err
}

// RoutineRunTarget supplies a directory for an unbound routine. RemoteID fences
// the project lookup against an edit that moved the routine to another owner.
type RoutineRunTarget struct {
	Directory string
	RemoteID  string
}

// ClaimRoutineRun creates the occurrence and its definition snapshot together.
// A competing claimant for the same routine occurrence receives claimed=false.
func (d *DB) ClaimRoutineRun(ctx context.Context, run RoutineRun, target ...RoutineRunTarget) (RoutineRun, bool, error) {
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return RoutineRun{}, false, fmt.Errorf("beginning routine run claim: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	routine, err := scanRoutine(tx.QueryRowContext(ctx, `SELECT `+routineColumns+` FROM routine WHERE id = ? AND deleted = 0`, run.RoutineID))
	if errors.Is(err, sql.ErrNoRows) {
		return RoutineRun{}, false, ErrRoutineNotFound
	}
	if err != nil {
		return RoutineRun{}, false, fmt.Errorf("reading routine for claim: %w", err)
	}
	run.RoutineUpdatedAt, run.RoutineName, run.Prompt, run.Directory, run.RemoteID, run.Agent, run.Model, run.SessionMode, run.TargetSessionID = routine.UpdatedAt, routine.Name, routine.Prompt, routine.Directory, routine.RemoteID, routine.Agent, routine.Model, routine.SessionMode, routine.SessionID
	if len(target) > 0 && target[0].Directory != "" {
		if run.RemoteID != target[0].RemoteID || (run.Directory != "" && run.Directory != target[0].Directory) {
			return RoutineRun{}, false, ErrRoutineProject
		}
		run.Directory = target[0].Directory
	}
	if run.Directory == "" {
		return RoutineRun{}, false, ErrRoutineProject
	}
	run.ArchiveSessionAfterSuccess, run.NotifyOnSuccess = routine.ArchiveSessionAfterSuccess, routine.NotifyOnSuccess
	run.Platform = routine.Platform
	run.Worktree, run.CleanupWorktree = routine.Worktree, routine.CleanupWorktree
	result, err := tx.ExecContext(ctx, `INSERT INTO routine_run (`+routineRunColumns+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT DO NOTHING`, run.ID, run.RoutineID, run.RoutineUpdatedAt, run.RoutineName, run.Prompt,
		run.Directory, run.RemoteID, run.Agent, run.Model, run.SessionMode, run.TargetSessionID, run.Trigger, run.Platform, run.SessionID, run.State, run.Error,
		run.OccurrenceAt, run.CreatedAt, run.StartedAt, run.FinishedAt, run.ArchiveSessionAfterSuccess, run.NotifyOnSuccess, run.Worktree, run.CleanupWorktree, run.WorktreePath)
	if err != nil {
		return RoutineRun{}, false, fmt.Errorf("claiming routine run: %w", err)
	}
	changed, err := result.RowsAffected()
	if err != nil {
		return RoutineRun{}, false, err
	}
	if changed == 0 {
		run, err = scanRoutineRun(tx.QueryRowContext(ctx, `SELECT `+routineRunColumns+` FROM routine_run WHERE routine_id = ? AND occurrence_at = ?`, run.RoutineID, run.OccurrenceAt))
		if errors.Is(err, sql.ErrNoRows) {
			return RoutineRun{}, false, ErrRoutineRunActive
		}
		return run, false, err
	}
	if err := tx.Commit(); err != nil {
		return RoutineRun{}, false, fmt.Errorf("committing routine run claim: %w", err)
	}
	return run, true, nil
}

func (d *DB) GetRoutineRun(ctx context.Context, id string) (RoutineRun, error) {
	run, err := scanRoutineRun(d.db.QueryRowContext(ctx, `SELECT `+routineRunColumns+` FROM routine_run WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return RoutineRun{}, ErrRoutineRunNotFound
	}
	if err != nil {
		return RoutineRun{}, fmt.Errorf("getting routine run: %w", err)
	}
	return run, nil
}

func (d *DB) ListRoutineRuns(ctx context.Context, routineID string) ([]RoutineRun, error) {
	return d.queryRoutineRuns(ctx, `SELECT `+routineRunColumns+` FROM routine_run WHERE routine_id = ? ORDER BY created_at DESC, id DESC`, routineID)
}

// RoutineRunCursor is the (created_at, id) of the oldest run already shown;
// the zero value starts at the newest run.
type RoutineRunCursor struct {
	CreatedAt int64
	ID        string
}

// ListRoutineRunsPage returns at most limit runs, newest first, strictly older
// than before. Keyset paging keeps pages stable while new runs are inserted.
func (d *DB) ListRoutineRunsPage(ctx context.Context, routineID string, limit int, before RoutineRunCursor) ([]RoutineRun, error) {
	if before.ID == "" {
		return d.queryRoutineRuns(ctx, `SELECT `+routineRunColumns+` FROM routine_run WHERE routine_id = ?
			ORDER BY created_at DESC, id DESC LIMIT ?`, routineID, limit)
	}
	return d.queryRoutineRuns(ctx, `SELECT `+routineRunColumns+` FROM routine_run WHERE routine_id = ? AND (created_at, id) < (?, ?)
		ORDER BY created_at DESC, id DESC LIMIT ?`, routineID, before.CreatedAt, before.ID, limit)
}

// LatestRoutineRuns maps each live routine to its newest run, one indexed
// lookup per routine (routine_run_history_idx).
func (d *DB) LatestRoutineRuns(ctx context.Context) (map[string]RoutineRun, error) {
	runs, err := d.queryRoutineRuns(ctx, `SELECT `+routineRunColumns+` FROM routine_run WHERE id IN (
		SELECT (SELECT id FROM routine_run WHERE routine_id = routine.id ORDER BY created_at DESC, id DESC LIMIT 1)
		FROM routine WHERE deleted = 0)`)
	if err != nil {
		return nil, err
	}
	latest := make(map[string]RoutineRun, len(runs))
	for _, run := range runs {
		latest[run.RoutineID] = run
	}
	return latest, nil
}

func (d *DB) queryRoutineRuns(ctx context.Context, query string, args ...any) ([]RoutineRun, error) {
	rows, err := d.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("listing routine runs: %w", err)
	}
	defer rows.Close()
	var runs []RoutineRun
	for rows.Next() {
		run, err := scanRoutineRun(rows)
		if err != nil {
			return nil, fmt.Errorf("scanning routine run: %w", err)
		}
		runs = append(runs, run)
	}
	return runs, rows.Err()
}

func (d *DB) ListRunningRoutineRuns(ctx context.Context) ([]RoutineRun, error) {
	rows, err := d.db.QueryContext(ctx, `SELECT `+routineRunColumns+` FROM routine_run WHERE state = 'running' ORDER BY created_at, id`)
	if err != nil {
		return nil, fmt.Errorf("listing running routine runs: %w", err)
	}
	defer rows.Close()
	var runs []RoutineRun
	for rows.Next() {
		run, err := scanRoutineRun(rows)
		if err != nil {
			return nil, fmt.Errorf("scanning running routine run: %w", err)
		}
		runs = append(runs, run)
	}
	return runs, rows.Err()
}

// RoutineSessions maps each session a routine launched to its routine ID.
// Sessions a routine merely prompted (session mode "existing") belong to the
// user and are not tagged. Callers that know which sessions they will ask
// about use RoutineSessionsFor; this full map serves whole-inventory reads
// such as startup provenance migration. The newest run wins per session,
// with rowid (insertion order) breaking created_at ties — the precedence the
// previous `ORDER BY created_at` scan produced, made explicit.
// routineSessionsSQL streams every linked run of every session (the full
// overlay inventory); plan tests assert it reads through the overlay index.
const routineSessionsSQL = `SELECT platform, session_id, routine_id, created_at, rowid
	FROM routine_run WHERE session_id != '' AND session_mode != 'existing'`

func (d *DB) RoutineSessions(ctx context.Context) (map[Key]string, error) {
	rows, err := d.db.QueryContext(ctx, routineSessionsSQL)
	if err != nil {
		return nil, fmt.Errorf("listing routine sessions: %w", err)
	}
	defer rows.Close()
	type overlayWinner struct {
		routineID string
		createdAt int64
		rowid     int64
	}
	sessions := make(map[Key]string)
	newest := make(map[Key]overlayWinner)
	for rows.Next() {
		var key Key
		var run overlayWinner
		if err := rows.Scan(&key.Platform, &key.SessionID, &run.routineID, &run.createdAt, &run.rowid); err != nil {
			return nil, fmt.Errorf("scanning routine session: %w", err)
		}
		if prev, ok := newest[key]; ok && (prev.createdAt > run.createdAt || (prev.createdAt == run.createdAt && prev.rowid >= run.rowid)) {
			continue
		}
		newest[key] = run
		sessions[key] = run.routineID
	}
	return sessions, rows.Err()
}

// routineSessionsForSQL selects the winning linked run per requested
// identity inside SQLite: the partial overlay index seeks the identity, the
// key's implicit rowid tail makes the backward walk stop at the exact winner
// (newest created_at, then later insertion), and the outer rowid join reads
// that one row. Reused sessions with thousands of historical runs cost one
// seek and one row per identity, not their whole history.
const routineSessionsForSQL = `SELECT w.platform, w.session_id, w.routine_id
	FROM json_each(?) k CROSS JOIN routine_run w ON w.rowid = (
		SELECT r.rowid FROM routine_run r
		WHERE r.platform = json_extract(k.value,'$.Platform') AND r.session_id = json_extract(k.value,'$.SessionID')
		AND r.session_id != '' AND r.session_mode != 'existing'
		ORDER BY r.created_at DESC, r.rowid DESC LIMIT 1)`

// RoutineSessionsFor maps the requested session identities to routine IDs,
// seeking each through routine_run_session_overlay_idx instead of reading
// retained history. The result is the RoutineSessions map restricted to
// keys: a key is absent exactly when the full map has no entry for it, so
// callers probing route and folded-native identities per session and parent
// read identical tag values.
func (d *DB) RoutineSessionsFor(ctx context.Context, keys []Key) (map[Key]string, error) {
	sessions := make(map[Key]string, len(keys))
	if len(keys) == 0 {
		return sessions, nil
	}
	raw, err := json.Marshal(keys)
	if err != nil {
		return nil, err
	}
	return d.scanRoutineSessions(ctx, routineSessionsForSQL, string(raw))
}

func (d *DB) scanRoutineSessions(ctx context.Context, query string, args ...any) (map[Key]string, error) {
	rows, err := d.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("listing routine sessions: %w", err)
	}
	defer rows.Close()
	sessions := make(map[Key]string)
	for rows.Next() {
		var key Key
		var routineID string
		if err := rows.Scan(&key.Platform, &key.SessionID, &routineID); err != nil {
			return nil, fmt.Errorf("scanning routine session: %w", err)
		}
		sessions[key] = routineID
	}
	return sessions, rows.Err()
}

func (d *DB) LinkRoutineRun(ctx context.Context, id, platform, sessionID string, startedAt int64, bindRoutine bool) error {
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("beginning routine run link: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if bindRoutine {
		if _, err := tx.ExecContext(ctx, `UPDATE routine SET session_id = ? WHERE id = (
			SELECT routine_id FROM routine_run WHERE id = ? AND session_mode = 'reuse' AND target_session_id = ''
		) AND directory = (SELECT directory FROM routine_run WHERE id = ?) AND remote_id = (SELECT remote_id FROM routine_run WHERE id = ?)
		AND session_mode = 'reuse' AND session_id = ''`, sessionID, id, id, id); err != nil {
			return fmt.Errorf("binding routine session: %w", err)
		}
	}
	result, err := tx.ExecContext(ctx, `UPDATE routine_run SET platform = ?, session_id = ?, started_at = ? WHERE id = ? AND state = 'running'`, platform, sessionID, startedAt, id)
	if err != nil {
		return fmt.Errorf("linking routine run: %w", err)
	}
	changed, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if changed == 0 {
		return ErrRoutineRunNotFound
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("committing routine run link: %w", err)
	}
	return nil
}

// FinishRoutineRun settles a claimed occurrence and advances its routine in
// one transaction. Successful delete-after-success routines are soft deleted.
// reply, the session's final assistant text, is only shown in the Inbox item,
// which is posted for a successful run only when the run's routine opted in.
//
// A consuming run advances the routine if it is unchanged since the claim or
// still due at this run's occurrence: an edit that kept the schedule (a
// prompt-only patch) must not strand the occurrence, while a schedule edit
// moves next_due_at and is left alone.
//
// advance is false for a run that did not consume a scheduled occurrence
// (manual, webhook). Such a run leaves next_due_at, enabled and updated_at
// alone, so it cannot invalidate the routine version an overlapping scheduled
// run captured and must match to consume its occurrence.
func (d *DB) FinishRoutineRun(ctx context.Context, id, runState, errorText, reply string, finishedAt, nextDueAt int64, enabled, advance bool) (bool, error) {
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return false, fmt.Errorf("beginning routine run finish: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	var routineID string
	var routineUpdatedAt, occurrenceAt int64
	if err := tx.QueryRowContext(ctx, `SELECT routine_id, routine_updated_at, occurrence_at FROM routine_run WHERE id = ? AND state = 'running'`, id).Scan(&routineID, &routineUpdatedAt, &occurrenceAt); errors.Is(err, sql.ErrNoRows) {
		return false, nil
	} else if err != nil {
		return false, fmt.Errorf("reading routine run for finish: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE routine_run SET state = ?, error = ?, finished_at = ? WHERE id = ? AND state = 'running'`, runState, errorText, finishedAt, id); err != nil {
		return false, fmt.Errorf("finishing routine run: %w", err)
	}
	if !advance {
		if runState == "success" {
			if _, err := tx.ExecContext(ctx, `UPDATE routine SET next_due_at = 0, enabled = 0, deleted = 1, deleted_at = ?, updated_at = ?
				WHERE id = ? AND deleted = 0 AND delete_after_success = 1 AND updated_at = ?`, finishedAt, finishedAt, routineID, routineUpdatedAt); err != nil {
				return false, fmt.Errorf("deleting successful routine: %w", err)
			}
		}
	} else if runState == "success" {
		if _, err := tx.ExecContext(ctx, `UPDATE routine SET
			next_due_at = CASE WHEN delete_after_success = 1 THEN 0 ELSE ? END,
			enabled = CASE WHEN delete_after_success = 1 THEN 0 ELSE ? END,
			deleted = CASE WHEN delete_after_success = 1 THEN 1 ELSE deleted END,
			deleted_at = CASE WHEN delete_after_success = 1 THEN ? ELSE deleted_at END,
			updated_at = ? WHERE id = ? AND deleted = 0 AND (updated_at = ? OR next_due_at = ?)`, nextDueAt, enabled, finishedAt, finishedAt, routineID, routineUpdatedAt, occurrenceAt); err != nil {
			return false, fmt.Errorf("advancing successful routine: %w", err)
		}
	} else if _, err := tx.ExecContext(ctx, `UPDATE routine SET next_due_at = ?, enabled = ?, updated_at = ? WHERE id = ? AND deleted = 0 AND (updated_at = ? OR next_due_at = ?)`, nextDueAt, enabled, finishedAt, routineID, routineUpdatedAt, occurrenceAt); err != nil {
		return false, fmt.Errorf("advancing failed routine: %w", err)
	}
	body := fmt.Sprintf("Run %s finished with status **%s**.\n\n", id, runState)
	for _, section := range []string{errorText, reply} {
		if section = strings.TrimSpace(section); section != "" {
			body += section + "\n\n"
		}
	}
	body += "[View routines](/routines)"
	if _, err := tx.ExecContext(ctx, `INSERT INTO inbox_item (id, title, body, created_at, category, session_json)
		SELECT ?, routine_name || ': ' || ?, ?, ?, 'routine',
		CASE WHEN platform <> '' AND session_id <> '' THEN json_object('platform', platform, 'sessionId', session_id) ELSE '' END
		FROM routine_run WHERE id = ? AND (? <> 'success' OR notify_on_success = 1)`, "routine-"+id, runState, body, finishedAt, id, runState); err != nil {
		return false, fmt.Errorf("notifying routine completion: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("committing routine run finish: %w", err)
	}
	return true, nil
}
