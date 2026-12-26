package state

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strconv"
	"time"
)

// SetAutoApprove enables or disables the auto-approve judge for a
// specific (platform, session) pair. Overwrites any existing row.
func (d *DB) SetAutoApprove(ctx context.Context, platform, sessionID string, enabled bool) error {
	val := 0
	if enabled {
		val = 1
	}
	_, err := d.db.ExecContext(ctx, `
		INSERT INTO session_auto_approve (platform, session_id, enabled, updated_at)
		VALUES (?, ?, ?, ?)
		ON CONFLICT(platform, session_id) DO UPDATE SET
			enabled    = excluded.enabled,
			updated_at = excluded.updated_at
	`, platform, sessionID, val, time.Now().UnixMilli())
	if err != nil {
		return fmt.Errorf("setting auto-approve: %w", err)
	}
	return nil
}

// GetAutoApprove returns whether the auto-approve judge is explicitly
// enabled for the given session. The second return value is false when
// no per-session override exists (caller should use the global default).
func (d *DB) GetAutoApprove(ctx context.Context, platform, sessionID string) (enabled bool, exists bool, err error) {
	var val int
	err = d.db.QueryRowContext(ctx,
		`SELECT enabled FROM session_auto_approve WHERE platform = ? AND session_id = ?`,
		platform, sessionID,
	).Scan(&val)
	if err == sql.ErrNoRows {
		return false, false, nil
	}
	if err != nil {
		return false, false, fmt.Errorf("getting auto-approve: %w", err)
	}
	return val != 0, true, nil
}

type ApprovalActor string

const (
	ApprovalActorAI   ApprovalActor = "ai"
	ApprovalActorUser ApprovalActor = "user"
	// ApprovalActorPlugin is a plugin answering a prompt of its own run.
	ApprovalActorPlugin ApprovalActor = "plugin"
)

type ApprovalReply string

const (
	ApprovalReplyOnce   ApprovalReply = "once"
	ApprovalReplyAlways ApprovalReply = "always"
)

// ApprovedPermission holds one approved permission for audit, inheritance,
// and conversation footnotes.
//
// Reasoning is the LLM judge's one-line conclusion. It is never used to
// determine provenance and remains empty for user approvals.
type ApprovedPermission struct {
	PermissionID   string
	PermissionText string
	Patterns       []string
	JudgeSessionID string
	Reasoning      string
	ApprovedBy     ApprovalActor
	Reply          ApprovalReply
	Metadata       map[string]any
	AskedAt        int64
	ApprovedAt     int64
	// ContextBound approvals are audit-only, never inherited by child sessions.
	ContextBound bool
}

func (p ApprovedPermission) UserApproved() bool {
	return p.ApprovedBy == ApprovalActorUser
}

// RecordApprovedPermission persists one auto-approved permission for a
// session. Idempotent: repeated calls with the same permission_id
// silently overwrite the existing row.
func (d *DB) RecordApprovedPermission(ctx context.Context, platform, sessionID string, p ApprovedPermission) error {
	if p.ApprovedBy == "" {
		p.ApprovedBy = ApprovalActorAI
	}
	if p.Reply == "" {
		p.Reply = ApprovalReplyOnce
	}
	if p.ApprovedBy != ApprovalActorUser && p.ApprovedBy != ApprovalActorAI && p.ApprovedBy != ApprovalActorPlugin {
		return fmt.Errorf("recording approved permission: invalid approved_by %q", p.ApprovedBy)
	}
	if p.Reply != ApprovalReplyOnce && p.Reply != ApprovalReplyAlways {
		return fmt.Errorf("recording approved permission: invalid reply %q", p.Reply)
	}
	patternsJSON, err := encodePatterns(p.Patterns)
	if err != nil {
		return fmt.Errorf("encoding patterns: %w", err)
	}
	metadataJSON, err := encodeMetadata(p.Metadata)
	if err != nil {
		return fmt.Errorf("encoding metadata: %w", err)
	}
	_, err = d.db.ExecContext(ctx, `
		INSERT INTO auto_approved_permission
			(platform, session_id, permission_id, permission_text, patterns_json, judge_session_id, reasoning,
			 approved_by, reply, metadata_json, asked_at, approved_at, context_bound)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(platform, session_id, permission_id) DO UPDATE SET
			permission_text  = excluded.permission_text,
			patterns_json    = excluded.patterns_json,
			judge_session_id = excluded.judge_session_id,
			reasoning        = excluded.reasoning,
			approved_by      = excluded.approved_by,
			reply            = excluded.reply,
			metadata_json    = excluded.metadata_json,
			asked_at         = excluded.asked_at,
			approved_at      = excluded.approved_at,
			context_bound    = MAX(auto_approved_permission.context_bound, excluded.context_bound)
		-- An AI or plugin approval stands: a later observation of the same
		-- reply (replayed after a restart) carries no provenance of its own.
		WHERE auto_approved_permission.approved_by = 'user' OR excluded.approved_by != 'user'
	`, platform, sessionID, p.PermissionID, p.PermissionText, patternsJSON, p.JudgeSessionID, p.Reasoning,
		p.ApprovedBy, p.Reply, metadataJSON, p.AskedAt, p.ApprovedAt, p.ContextBound)
	if err != nil {
		return fmt.Errorf("recording approved permission: %w", err)
	}
	return nil
}

// ListApprovedPermissions returns all auto-approved permissions for a
// session, ordered by approval time ascending.
func (d *DB) ListApprovedPermissions(ctx context.Context, platform, sessionID string) ([]ApprovedPermission, error) {
	return d.listApprovedPermissions(ctx, `platform = ? AND session_id = ?`, platform, sessionID)
}

// ApprovedPermission returns the recorded approval of one permission.
func (d *DB) ApprovedPermission(ctx context.Context, platform, sessionID, permissionID string) (ApprovedPermission, bool, error) {
	rows, err := d.listApprovedPermissions(ctx, `platform = ? AND session_id = ? AND permission_id = ?`, platform, sessionID, permissionID)
	if err != nil || len(rows) == 0 {
		return ApprovedPermission{}, false, err
	}
	return rows[0], true, nil
}

func (d *DB) listApprovedPermissions(ctx context.Context, where string, args ...any) ([]ApprovedPermission, error) {
	rows, err := d.db.QueryContext(ctx, `
		SELECT permission_id, permission_text, patterns_json, judge_session_id, reasoning,
		       approved_by, reply, metadata_json, asked_at, approved_at, context_bound
		FROM auto_approved_permission
		WHERE `+where+`
		ORDER BY approved_at ASC
	`, args...)
	if err != nil {
		return nil, fmt.Errorf("listing approved permissions: %w", err)
	}
	defer rows.Close()

	var out []ApprovedPermission
	for rows.Next() {
		var p ApprovedPermission
		var patternsJSON, metadataJSON string
		if err := rows.Scan(&p.PermissionID, &p.PermissionText, &patternsJSON, &p.JudgeSessionID, &p.Reasoning,
			&p.ApprovedBy, &p.Reply, &metadataJSON, &p.AskedAt, &p.ApprovedAt, &p.ContextBound); err != nil {
			return nil, fmt.Errorf("scanning approved permission: %w", err)
		}
		p.Patterns, err = decodePatterns(patternsJSON)
		if err != nil {
			p.Patterns = nil
		}
		if err := json.Unmarshal([]byte(metadataJSON), &p.Metadata); err != nil {
			p.Metadata = map[string]any{}
		}
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("reading approved permissions: %w", err)
	}
	return out, nil
}

// PromptSection is a user-defined extra section appended to the judge prompt.
// Matches the PromptSection type in internal/server/autoapprove.go.
type PromptSection struct {
	Title   string `json:"title"`
	Content string `json:"content"`
	// Enabled is a pointer so legacy rows (persisted before this field
	// existed) unmarshal to nil and are treated as enabled.
	Enabled *bool `json:"enabled,omitempty"`
}

// GetPromptSections returns the persisted judge prompt sections, or an
// empty slice if none have been saved yet.
func (d *DB) GetPromptSections(ctx context.Context) ([]PromptSection, error) {
	if s := d.managedSnapshot(); s != nil {
		return append([]PromptSection{}, s.PromptSections...), nil
	}
	if d.fileConfig.Load() != nil {
		value, ok, err := d.GetSetting(ctx, managedPromptSectionsKey)
		if err != nil || !ok {
			return []PromptSection{}, err
		}
		var sections []PromptSection
		err = json.Unmarshal([]byte(value), &sections)
		return sections, err
	}
	var sectionsJSON string
	err := d.db.QueryRowContext(ctx, `SELECT sections_json FROM judge_prompt_sections WHERE id = 1`).Scan(&sectionsJSON)
	if err == sql.ErrNoRows {
		return []PromptSection{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("reading prompt sections: %w", err)
	}
	var out []PromptSection
	if err := json.Unmarshal([]byte(sectionsJSON), &out); err != nil {
		return []PromptSection{}, nil
	}
	return out, nil
}

// SetPromptSections persists the judge prompt sections, overwriting any
// existing row. Pass an empty slice to clear all custom sections.
func (d *DB) SetPromptSections(ctx context.Context, sections []PromptSection) (err error) {
	if err := d.rejectManagedWrite(managedPromptSectionsKey); err != nil {
		return err
	}
	defer func() {
		if err == nil {
			d.notifyManagedSettingsChange()
		}
	}()
	if sections == nil {
		sections = []PromptSection{}
	}
	b, err := json.Marshal(sections)
	if err != nil {
		return fmt.Errorf("encoding prompt sections: %w", err)
	}
	if d.fileConfig.Load() != nil {
		return d.SetSetting(ctx, managedPromptSectionsKey, string(b))
	}
	_, err = d.db.ExecContext(ctx, `
		INSERT INTO judge_prompt_sections (id, sections_json, updated_at)
		VALUES (1, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			sections_json = excluded.sections_json,
			updated_at    = excluded.updated_at
	`, string(b), time.Now().UnixMilli())
	if err != nil {
		return fmt.Errorf("saving prompt sections: %w", err)
	}
	return nil
}

// DefaultJudgeDelayMs is the delay used when no row exists in judge_settings.
const DefaultJudgeDelayMs = 5000

// GetJudgeDelayMs returns the configured delay (ms) the backend waits
// after a permission.asked event before starting the LLM judge.
// Returns defaultJudgeDelayMs when no row has been saved yet.
func (d *DB) GetJudgeDelayMs(ctx context.Context) (int64, error) {
	if s := d.managedSnapshot(); s != nil {
		return s.JudgeDelayMs, nil
	}
	if d.fileConfig.Load() != nil {
		value, ok, err := d.GetSetting(ctx, managedJudgeDelayKey)
		if err != nil || !ok {
			return DefaultJudgeDelayMs, err
		}
		return strconv.ParseInt(value, 10, 64)
	}
	var ms int64
	err := d.db.QueryRowContext(ctx, `SELECT delay_ms FROM judge_settings WHERE id = 1`).Scan(&ms)
	if err == sql.ErrNoRows {
		return DefaultJudgeDelayMs, nil
	}
	if err != nil {
		return DefaultJudgeDelayMs, fmt.Errorf("reading judge delay: %w", err)
	}
	return ms, nil
}

// SetJudgeDelayMs persists the judge delay. A value of 0 means no delay
// (judge fires immediately). Negative values are clamped to 0.
func (d *DB) SetJudgeDelayMs(ctx context.Context, ms int64) (err error) {
	if err := d.rejectManagedWrite(managedJudgeDelayKey); err != nil {
		return err
	}
	defer func() {
		if err == nil {
			d.notifyManagedSettingsChange()
		}
	}()
	if ms < 0 {
		ms = 0
	}
	if d.fileConfig.Load() != nil {
		return d.SetSetting(ctx, managedJudgeDelayKey, strconv.FormatInt(ms, 10))
	}
	_, err = d.db.ExecContext(ctx, `
		INSERT INTO judge_settings (id, delay_ms) VALUES (1, ?)
		ON CONFLICT(id) DO UPDATE SET delay_ms = excluded.delay_ms
	`, ms)
	if err != nil {
		return fmt.Errorf("saving judge delay: %w", err)
	}
	return nil
}

// encodePatterns marshals a string slice to a JSON array string.
func encodePatterns(patterns []string) (string, error) {
	if patterns == nil {
		patterns = []string{}
	}
	b, err := json.Marshal(patterns)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// decodePatterns unmarshals a JSON array string to a string slice.
func decodePatterns(s string) ([]string, error) {
	var out []string
	if err := json.Unmarshal([]byte(s), &out); err != nil {
		return nil, err
	}
	return out, nil
}

func encodeMetadata(metadata map[string]any) (string, error) {
	if metadata == nil {
		metadata = map[string]any{}
	}
	b, err := json.Marshal(metadata)
	return string(b), err
}
