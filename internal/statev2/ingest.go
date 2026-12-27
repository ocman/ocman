package statev2

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Commit durably applies one normalized batch. Acknowledgment and publication
// must happen only after it succeeds. It never calls platforms or lifecycle sinks.
func (d *DB) Commit(ctx context.Context, batch Batch) (CommitResult, error) {
	var result CommitResult
	if err := validateBatch(batch); err != nil {
		return result, err
	}
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return result, err
	}
	defer func() { _ = tx.Rollback() }()
	s := batch.Session
	if c := batch.Checkpoint; c != nil {
		cursor, err := checkpoint(ctx, tx, s.InstanceID, c.Stream)
		if err != nil {
			return result, err
		}
		if cursor == c.Cursor {
			if batch.Source == nil {
				return CommitResult{Duplicate: true}, nil
			}
			mismatch, err := applySource(ctx, tx, s.Key, batch.Source)
			if err != nil {
				return result, err
			}
			return CommitResult{Duplicate: true, UsageMismatch: mismatch}, tx.Commit()
		}
		if cursor != c.ExpectedCursor {
			return result, ErrConflict
		}
	}
	if err := applySession(ctx, tx, batch, &result); err != nil {
		return CommitResult{}, err
	}
	batch.Messages = expireRawMessages(batch.Messages, rawHistoryCutoff(time.Now()))
	// Only a complete snapshot removes messages it does not list, so a partial
	// batch can fold its own messages into the stored attention.
	var attentionIDs string
	var before attentionFold
	if batch.Complete {
		if err := markSnapshotContent(ctx, tx, batch); err != nil {
			return CommitResult{}, err
		}
	} else if attentionIDs, before, err = captureAttention(ctx, tx, s.Key, batch.Messages); err != nil {
		return CommitResult{}, err
	}
	if err := applyContent(ctx, tx, batch); err != nil {
		return CommitResult{}, err
	}
	if err := d.saveRawReplay(ctx, tx, s.Key, batch.RawReplay); err != nil {
		return CommitResult{}, err
	}
	if err := refreshSidebarRow(ctx, tx, s.Key); err != nil {
		return CommitResult{}, err
	}
	if batch.Complete {
		err = refreshSidebarAttention(ctx, tx, s.Key)
	} else {
		err = foldSidebarAttention(ctx, tx, s.Key, attentionIDs, before)
	}
	if err != nil {
		return CommitResult{}, err
	}
	if err := projectAnalytics(ctx, tx, batch); err != nil {
		return CommitResult{}, err
	}
	if err := refreshCommittedAnalytics(ctx, tx, batch); err != nil {
		return CommitResult{}, err
	}
	if err := recordOutboxUpdate(ctx, tx, s.Key, result.Revision); err != nil {
		return CommitResult{}, err
	}
	if c := batch.Checkpoint; c != nil {
		if err := saveCheckpoint(ctx, tx, s.InstanceID, *c); err != nil {
			return CommitResult{}, err
		}
	}
	if batch.Source != nil {
		if result.UsageMismatch, err = applySource(ctx, tx, s.Key, batch.Source); err != nil {
			return CommitResult{}, err
		}
	}
	if err := tx.Commit(); err != nil {
		return CommitResult{}, err
	}
	d.notifyCommitted(s.Key, result.Revision)
	return result, nil
}

// refreshCommittedAnalytics rebuilds a session summary only for an
// authoritative snapshot, which can drop records. Partial batches never
// remove anything, so only the messages they touch can change.
func refreshCommittedAnalytics(ctx context.Context, tx *sql.Tx, batch Batch) error {
	if batch.Complete {
		return rebuildAnalyticsSummary(ctx, tx, batch.Session.Key)
	}
	changed := StreamBatch{Messages: batch.Messages, Parts: batch.Parts}
	return refreshAnalyticsSummary(ctx, tx, batch.Session.Key, changedAnalyticsMessages(changed))
}

// markSnapshotContent marks retained rows the snapshot no longer lists. Rows it
// does list are left to applyContent: marking them too would rewrite the whole
// session, including every search document, on each snapshot.
func markSnapshotContent(ctx context.Context, tx *sql.Tx, batch Batch) error {
	messages := make([]string, len(batch.Messages))
	for i, m := range batch.Messages {
		messages[i] = m.ID
	}
	parts := make([][2]string, len(batch.Parts))
	for i, p := range batch.Parts {
		parts[i] = [2]string{p.MessageID, p.ID}
	}
	for _, mark := range []struct {
		stmt string
		ids  any
	}{
		{`UPDATE message SET source_deleted=1 WHERE instance_id=?1 AND session_id=?2 AND source_deleted=0
			AND id NOT IN (SELECT value FROM json_each(?3))`, messages},
		// A miss on a two-column NOT IN scans the whole list, so a large
		// removal would be quadratic. Resolve listed parts to rowids instead.
		{`UPDATE part SET source_deleted=1 WHERE instance_id=?1 AND session_id=?2 AND source_deleted=0
			AND rowid NOT IN (SELECT p.rowid FROM json_each(?3) e CROSS JOIN part p
				ON p.instance_id=?1 AND p.session_id=?2 AND p.message_id=json_extract(e.value,'$[0]') AND p.id=json_extract(e.value,'$[1]'))`, parts},
	} {
		ids, err := json.Marshal(mark.ids)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, mark.stmt, batch.Session.InstanceID, batch.Session.SessionID, string(ids)); err != nil {
			return err
		}
	}
	return nil
}

func applySession(ctx context.Context, tx *sql.Tx, batch Batch, result *CommitResult) error {
	s := batch.Session
	revision, _, err := sessionRevision(ctx, tx, s.Key)
	if err != nil {
		return err
	}
	if revision != batch.ExpectedRevision {
		return ErrConflict
	}
	result.Revision = revision + 1
	// A partial snapshot may omit or late-bind creation time, so it can only
	// fill an unknown value or move a known one earlier.
	return upsertSession(ctx, tx, s, result.Revision, batch.Complete && !batch.PreserveEarlierCreatedAt)
}

func sessionRevision(ctx context.Context, tx *sql.Tx, key Key) (int64, bool, error) {
	var revision int64
	err := tx.QueryRowContext(ctx, `SELECT revision FROM session WHERE instance_id=? AND id=?`, key.InstanceID, key.SessionID).Scan(&revision)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}
	return revision, err == nil, err
}

func upsertSession(ctx context.Context, tx *sql.Tx, s Session, revision int64, replaceCreatedAt bool) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO session(instance_id,id,title,directory,created_at,updated_at,source_deleted,revision,extensions,parent_id,project_id,read_format,is_subagent)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT(instance_id,id) DO UPDATE SET
		title=excluded.title,directory=excluded.directory,
		created_at=CASE WHEN ? OR session.created_at=0 THEN excluded.created_at
			WHEN excluded.created_at=0 THEN session.created_at
			ELSE MIN(session.created_at,excluded.created_at) END,
		updated_at=excluded.updated_at,
		source_deleted=excluded.source_deleted,revision=excluded.revision,extensions=excluded.extensions,
		parent_id=excluded.parent_id,project_id=excluded.project_id,read_format=excluded.read_format,is_subagent=excluded.is_subagent`,
		s.InstanceID, s.SessionID, s.Title, s.Directory, s.CreatedAt, s.UpdatedAt, s.SourceDeleted, revision, jsonValue(s.Extensions),
		s.ParentID, s.ProjectID, s.ReadFormat, s.Subagent, replaceCreatedAt)
	return err
}

func recordOutboxUpdate(ctx context.Context, tx *sql.Tx, key Key, revision int64) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO change_outbox(instance_id,session_id,revision,kind) VALUES(?,?,?,'updated')`,
		key.InstanceID, key.SessionID, revision)
	return err
}

func saveCheckpoint(ctx context.Context, tx *sql.Tx, instanceID string, c CheckpointUpdate) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO checkpoint(instance_id,stream,cursor) VALUES(?,?,?)
		ON CONFLICT(instance_id,stream) DO UPDATE SET cursor=excluded.cursor`, instanceID, c.Stream, c.Cursor)
	return err
}

func validCheckpoint(c CheckpointUpdate) bool {
	return c.Stream != "" && c.Cursor != "" && c.Cursor != c.ExpectedCursor
}

// Both upserts skip rows that already hold the supplied values, so repeating
// known content writes nothing and fires no search trigger. Every updated
// column must also appear in the comparison.
const upsertMessage = `INSERT INTO message(instance_id,session_id,id,position,role,model,created_at,completed_at,source_deleted,extensions,
	provider,cost,tokens_input,tokens_output,tokens_reasoning,tokens_cache_read,tokens_cache_write,finish,has_error,error_name,agent,conversation_visible)
	VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT(instance_id,session_id,id) DO UPDATE SET
	position=excluded.position,role=excluded.role,model=excluded.model,created_at=excluded.created_at,
	completed_at=excluded.completed_at,source_deleted=excluded.source_deleted,extensions=excluded.extensions,
	provider=excluded.provider,cost=excluded.cost,tokens_input=excluded.tokens_input,tokens_output=excluded.tokens_output,
	tokens_reasoning=excluded.tokens_reasoning,tokens_cache_read=excluded.tokens_cache_read,
	tokens_cache_write=excluded.tokens_cache_write,finish=excluded.finish,has_error=excluded.has_error,error_name=excluded.error_name,agent=excluded.agent,conversation_visible=excluded.conversation_visible
	WHERE (message.position,message.role,message.model,message.created_at,message.completed_at,message.source_deleted,message.extensions,
		message.provider,message.cost,message.tokens_input,message.tokens_output,message.tokens_reasoning,message.tokens_cache_read,
		message.tokens_cache_write,message.finish,message.has_error,message.error_name,message.agent,message.conversation_visible) IS NOT
		(excluded.position,excluded.role,excluded.model,excluded.created_at,excluded.completed_at,excluded.source_deleted,excluded.extensions,
		excluded.provider,excluded.cost,excluded.tokens_input,excluded.tokens_output,excluded.tokens_reasoning,excluded.tokens_cache_read,
		excluded.tokens_cache_write,excluded.finish,excluded.has_error,excluded.error_name,excluded.agent,excluded.conversation_visible)`

// partOutputExpired keeps an archived tool payload when the source still sends
// the full output. That difference alone is therefore not a change.
const partOutputExpired = `(part.kind='tool' AND excluded.kind='tool' AND json_extract(part.extensions,'$.state.metadata.ocmanOutputExpired') IS 1)`

const upsertPart = `INSERT INTO part(instance_id,session_id,message_id,id,position,kind,text,source_deleted,extensions,created_at,text_present)
	VALUES(?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT(instance_id,session_id,message_id,id) DO UPDATE SET
	position=excluded.position,kind=excluded.kind,text=excluded.text,source_deleted=excluded.source_deleted,
	extensions=CASE WHEN ` + partOutputExpired + ` THEN part.extensions ELSE excluded.extensions END,
	created_at=excluded.created_at,text_present=excluded.text_present
	WHERE (part.position,part.kind,part.text,part.source_deleted,part.created_at,part.text_present) IS NOT
		(excluded.position,excluded.kind,excluded.text,excluded.source_deleted,excluded.created_at,excluded.text_present)
		OR (part.extensions IS NOT excluded.extensions AND NOT ` + partOutputExpired + `)`

func applyContent(ctx context.Context, tx *sql.Tx, batch Batch) error {
	s := batch.Session
	if len(batch.Messages) > 0 {
		stmt, err := tx.PrepareContext(ctx, upsertMessage)
		if err != nil {
			return err
		}
		defer stmt.Close()
		for _, m := range batch.Messages {
			if _, err := stmt.ExecContext(ctx,
				s.InstanceID, s.SessionID, m.ID, m.Position, m.Role, m.Model, m.CreatedAt, m.CompletedAt, m.SourceDeleted, jsonValue(m.Extensions),
				m.Provider, m.Cost, m.TokensInput, m.TokensOutput, m.TokensReasoning, m.TokensCacheRead, m.TokensCacheWrite, m.Finish, m.HasError, m.ErrorName, m.Agent, m.ConversationVisible); err != nil {
				return err
			}
		}
	}
	if len(batch.Parts) > 0 {
		stmt, err := tx.PrepareContext(ctx, upsertPart)
		if err != nil {
			return err
		}
		defer stmt.Close()
		for _, p := range batch.Parts {
			if _, err := stmt.ExecContext(ctx,
				s.InstanceID, s.SessionID, p.MessageID, p.ID, p.Position, p.Kind, p.Text, p.SourceDeleted, jsonValue(p.Extensions), p.CreatedAt, p.TextPresent); err != nil {
				return err
			}
		}
	}
	return nil
}

type rowQuerier interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func checkpoint(ctx context.Context, q rowQuerier, instanceID, stream string) (string, error) {
	var cursor string
	err := q.QueryRowContext(ctx, `SELECT cursor FROM checkpoint WHERE instance_id=? AND stream=?`, instanceID, stream).Scan(&cursor)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return cursor, err
}

func (d *DB) Checkpoint(ctx context.Context, instanceID, stream string) (string, error) {
	return checkpoint(ctx, d.reader(), instanceID, stream)
}

// Checkpoints reads every cursor of an instance whose stream starts with
// prefix, keyed by the remainder. Catch-up compares many sessions at once
// without one query per session.
func (d *DB) Checkpoints(ctx context.Context, instanceID, prefix string) (map[string]string, error) {
	// substr() avoids LIKE wildcards in caller-supplied prefixes.
	rows, err := d.reader().QueryContext(ctx, `SELECT stream,cursor FROM checkpoint WHERE instance_id=? AND substr(stream,1,?)=?`,
		instanceID, len(prefix), prefix)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var stream, cursor string
		if err := rows.Scan(&stream, &cursor); err != nil {
			return nil, err
		}
		out[strings.TrimPrefix(stream, prefix)] = cursor
	}
	return out, rows.Err()
}

// CommitObserver learns each session revision after its transaction commits.
// It runs on the committing goroutine and must not block or call back into
// the store; hand the notification to another goroutine instead.
type CommitObserver func(Key, int64)

// OnCommitted installs the observer for later commits, replacing any earlier
// one. A nil observer stops notifications.
func (d *DB) OnCommitted(fn CommitObserver) {
	if fn == nil {
		d.committed.Store(nil)
		return
	}
	d.committed.Store(&fn)
}

func (d *DB) notifyCommitted(key Key, revision int64) {
	if fn := d.committed.Load(); fn != nil && revision > 0 {
		(*fn)(key, revision)
	}
}

func jsonValue(raw json.RawMessage) string {
	if len(raw) == 0 {
		return "{}"
	}
	return string(raw)
}

func validateBatch(b Batch) error {
	if b.Session.InstanceID == "" || b.Session.SessionID == "" || b.ExpectedRevision < 0 {
		return fmt.Errorf("statev2: invalid session identity or revision")
	}
	if c := b.Checkpoint; c != nil && !validCheckpoint(*c) {
		return fmt.Errorf("statev2: checkpoint must advance a named stream")
	}
	// Content constraints, JSON validity and parent identities are checked by
	// SQLite inside the same transaction as the checkpoint and outbox.
	return nil
}
