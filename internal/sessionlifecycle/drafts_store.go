package sessionlifecycle

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/ocman/ocman/internal/httpx"
	"github.com/ocman/ocman/internal/state"
	log "github.com/sirupsen/logrus"
)

var Schema = state.ModuleSchema{
	Module: "sessionlifecycle", Tables: []string{"conversation_draft"},
	Migrations: []func(*sql.Tx) error{func(tx *sql.Tx) error {
		_, err := tx.Exec(`CREATE TABLE conversation_draft (
			id TEXT PRIMARY KEY, metadata TEXT NOT NULL, phase TEXT NOT NULL DEFAULT 'draft',
			request TEXT NOT NULL DEFAULT '', result TEXT NOT NULL DEFAULT '',
			steps TEXT NOT NULL DEFAULT '{}', error TEXT NOT NULL DEFAULT '',
			created_at INTEGER NOT NULL, submitted_at INTEGER NOT NULL DEFAULT 0
		)`)
		return err
	}, func(tx *sql.Tx) error {
		_, err := tx.Exec(`ALTER TABLE conversation_draft ADD COLUMN error_version INTEGER NOT NULL DEFAULT 0;
			ALTER TABLE conversation_draft ADD COLUMN archived_error_version INTEGER NOT NULL DEFAULT -1;
			UPDATE conversation_draft SET error_version=1 WHERE error<>''`)
		return err
	}, func(tx *sql.Tx) error {
		if _, err := tx.Exec(`ALTER TABLE conversation_draft ADD COLUMN updated_at INTEGER NOT NULL DEFAULT 0`); err != nil {
			return err
		}
		// Existing rows have no edit timestamp. Give them the full grace period.
		_, err := tx.Exec(`UPDATE conversation_draft SET updated_at=? WHERE phase='draft'`, time.Now().UnixMilli())
		return err
	}, func(tx *sql.Tx) error {
		_, err := tx.Exec(`ALTER TABLE conversation_draft ADD COLUMN parent_platform TEXT NOT NULL DEFAULT '';
			ALTER TABLE conversation_draft ADD COLUMN parent_session_id TEXT NOT NULL DEFAULT ''`)
		return err
	}, indexDraftList},
}

// indexDraftList holds every column the list reads for a finished draft. Most
// of them are stored after the request, so reading them from the table walks
// through the whole submitted prompt and its attachments. Metadata comes last
// because it holds the text of an unsent draft.
func indexDraftList(tx *sql.Tx) error {
	_, err := tx.Exec(`CREATE INDEX conversation_draft_list ON conversation_draft(created_at, id, phase, error,
		submitted_at, error_version, archived_error_version, updated_at, parent_session_id, metadata)`)
	return err
}

// ConversationDraft keeps the application identity before a native session exists.
// Accepted prompts and setup receipts are durable; browser drafts are only a cache.
type ConversationDraft struct {
	ID                string            `json:"id"`
	Metadata          json.RawMessage   `json:"metadata"`
	Phase             string            `json:"phase"`
	Request           json.RawMessage   `json:"request,omitempty"`
	Result            json.RawMessage   `json:"result,omitempty"`
	Steps             map[string]string `json:"steps"`
	Error             string            `json:"error,omitempty"`
	CreatedAt         int64             `json:"createdAt"`
	SubmittedAt       int64             `json:"submittedAt,omitempty"`
	Revision          string            `json:"revision"`
	Archived          bool              `json:"archived"`
	ErrorVersion      int64             `json:"errorVersion"`
	ErrorAcknowledged bool              `json:"errorAcknowledged"`
	SetupRetryable    bool              `json:"setupRetryable"`
	ParentSessionID   string            `json:"parentSessionId,omitempty"`
	updatedAt         int64
}

// logFields names the draft's platform and progress in the request's diagnostics.
func (d ConversationDraft) logFields(w http.ResponseWriter) {
	var target Target
	if json.Unmarshal(d.Request, &target) != nil {
		_ = json.Unmarshal(d.Metadata, &target)
	}
	httpx.AddLogFields(w, log.Fields{"draft_phase": d.Phase, "platform": target.Platform, "directory": target.Directory})
}

type draftStore struct{ db *sql.DB }

var errDraftSubmissionConflict = errors.New("the first submission is already persisted")

func scanDraft(scan func(...any) error) (d ConversationDraft, err error) {
	var meta, request, result, steps string
	err = scan(&d.ID, &meta, &d.Phase, &request, &result, &steps, &d.Error, &d.CreatedAt, &d.SubmittedAt, &d.Archived, &d.ErrorVersion, &d.ErrorAcknowledged, &d.updatedAt, &d.ParentSessionID)
	d.Metadata = json.RawMessage(meta)
	d.Revision = draftVersion(d.Metadata)
	if request != "" {
		d.Request = json.RawMessage(request)
	}
	if result != "" {
		d.Result = json.RawMessage(result)
	}
	if err == nil {
		err = json.Unmarshal([]byte(steps), &d.Steps)
	}
	if err == nil {
		d.SetupRetryable = canRetryDraftSetup(d)
	}
	return
}

// Ocman draft IDs are globally allocated, before an owner/native binding exists.
const (
	draftColumns = `id,metadata,phase,request,result,steps,` + draftStateColumns
	// The list omits what finished drafts submitted. Attachments make those
	// requests large, and dashboards poll the list, so they are never read:
	// the index conversation_draft_list must hold every other column here.
	draftListColumns = `id,metadata,phase,CASE phase WHEN 'ready' THEN '' ELSE request END,
	CASE phase WHEN 'ready' THEN '' ELSE result END,CASE phase WHEN 'ready' THEN 'null' ELSE steps END,` + draftStateColumns
	draftListSQL      = `SELECT ` + draftListColumns + ` FROM conversation_draft ORDER BY created_at,id`
	draftStateColumns = `error,created_at,submitted_at,
	conversation_draft.id IN (SELECT session_id FROM archived_session), error_version, error_version<=archived_error_version, updated_at, parent_session_id`
)

func (s draftStore) get(ctx context.Context, id string) (ConversationDraft, error) {
	return scanDraft(s.db.QueryRowContext(ctx, `SELECT `+draftColumns+` FROM conversation_draft WHERE id=?`, id).Scan)
}

func (s draftStore) list(ctx context.Context) ([]ConversationDraft, error) {
	rows, err := s.db.QueryContext(ctx, draftListSQL)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ConversationDraft{}
	for rows.Next() {
		d, err := scanDraft(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// DraftParent keeps lineage separate from browser-editable draft metadata.
type DraftParent struct{ Platform, SessionID string }

func (s draftStore) create(ctx context.Context, metadata json.RawMessage, parent DraftParent) (string, error) {
	id := "ocm_" + uuid.NewString()
	now := time.Now().UnixMilli()
	_, err := s.db.ExecContext(ctx, `INSERT INTO conversation_draft(id,metadata,created_at,updated_at,parent_platform,parent_session_id) VALUES(?,?,?,?,?,?)`,
		id, string(metadata), now, now, parent.Platform, parent.SessionID)
	return id, err
}

func (s draftStore) parent(ctx context.Context, id string) (DraftParent, error) {
	var parent DraftParent
	err := s.db.QueryRowContext(ctx, `SELECT parent_platform,parent_session_id FROM conversation_draft WHERE id=?`, id).Scan(&parent.Platform, &parent.SessionID)
	if errors.Is(err, sql.ErrNoRows) {
		return DraftParent{}, nil
	}
	return parent, err
}

// accept commits the complete first payload and its target, even if autosave never ran.
// Replays are reads. Neither a lost response nor a peer tab can start it twice.
func (s draftStore) accept(ctx context.Context, id string, request []byte) (ConversationDraft, bool, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return ConversationDraft{}, false, err
	}
	defer func() { _ = tx.Rollback() }()
	now := time.Now().UnixMilli()
	res, err := tx.ExecContext(ctx, `INSERT INTO conversation_draft(id,metadata,phase,request,created_at,updated_at,submitted_at)
		VALUES(:id,json_object('draftId',:id,'directory',json_extract(:request,'$.directory'),
			'remoteId',json_extract(:request,'$.remoteId'),'platform',json_extract(:request,'$.platform'),
			'title',json_extract(:request,'$.title'),'cloneUrl',json_extract(:request,'$.cloneUrl')),
			'accepted',:request,:now,:now,:now)
		ON CONFLICT(id) DO UPDATE SET phase=excluded.phase,metadata=excluded.metadata,request=excluded.request,
			updated_at=excluded.updated_at,submitted_at=excluded.submitted_at WHERE conversation_draft.phase='draft'`,
		sql.Named("id", id), sql.Named("request", string(request)), sql.Named("now", now))
	if err != nil {
		return ConversationDraft{}, false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return ConversationDraft{}, false, err
	}
	d, err := scanDraft(tx.QueryRowContext(ctx, `SELECT `+draftColumns+` FROM conversation_draft WHERE id=?`, id).Scan)
	if err == nil && n == 0 && string(d.Request) != string(request) {
		err = errDraftSubmissionConflict
	}
	if err == nil {
		err = tx.Commit()
	}
	return d, n == 1, err
}

func (s draftStore) progress(ctx context.Context, id, step, value string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE conversation_draft SET steps=json_set(steps,?,?) WHERE id=?`, `$.`+step, value, id)
	return err
}

func (s draftStore) finish(ctx context.Context, id string, result []byte, message string) error {
	if !json.Valid(result) {
		result = nil
	}
	phase := "ready"
	if message != "" {
		phase = "failed"
	}
	_, err := s.db.ExecContext(ctx, `UPDATE conversation_draft SET phase=?,result=CASE WHEN ?='' THEN result ELSE ? END,error=?,
		error_version=error_version+CASE WHEN ?<>'' THEN 1 ELSE 0 END WHERE id=?`, phase, string(result), string(result), message, message, id)
	return err
}

// Confirm the binding before first delivery so an interruption cannot erase
// the distinction between uncertain allocation and a retryable delivery.
func (s draftStore) confirmed(ctx context.Context, id string, result map[string]any) error {
	raw, err := json.Marshal(result)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `UPDATE conversation_draft SET phase='delivering',result=? WHERE id=?`, string(raw), id)
	return err
}

// A durable completed prompt step proves admission succeeded. Everything else
// stays interrupted. Neither case replays worktrees, allocation or delivery.
func (s draftStore) recover(ctx context.Context) error {
	done := `json_extract(steps,'$.prompt')='done' AND json_extract(CASE WHEN json_valid(result) THEN result ELSE '{}' END,'$.sessionId')=id`
	_, err := s.db.ExecContext(ctx, `UPDATE conversation_draft SET
		phase=CASE WHEN `+done+` THEN 'ready' ELSE 'interrupted' END,
		error_version=error_version+CASE WHEN `+done+` THEN 0 ELSE 1 END,
		error=CASE WHEN `+done+` THEN '' ELSE 'Setup was interrupted. The saved prompt has not been replayed.' END,
		result=CASE WHEN `+done+` THEN json_set(result,'$.firstMessageSent',json('true'),'$.firstMessageError','') ELSE result END
		WHERE phase IN ('accepted','starting','delivering')`)
	return err
}
