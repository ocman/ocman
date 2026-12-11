// Package prworkflow persists session PR links and opt-in background watches.
package prworkflow

import (
	"context"
	"database/sql"
	"encoding/json"

	"github.com/ocman/ocman/internal/forge"
	"github.com/ocman/ocman/internal/state"
)

var Schema = state.ModuleSchema{Module: "pr-workflow", Tables: []string{"session_pull_request", "pr_workflow_import"}, Migrations: []func(*sql.Tx) error{func(tx *sql.Tx) error {
	_, err := tx.Exec(`CREATE TABLE session_pull_request (platform TEXT NOT NULL, session_id TEXT NOT NULL, host TEXT NOT NULL, repo TEXT NOT NULL, number INTEGER NOT NULL, payload TEXT NOT NULL, PRIMARY KEY(platform,session_id,host,repo,number))`)
	return err
}, func(tx *sql.Tx) error {
	_, err := tx.Exec(`CREATE TABLE pr_workflow_import (receipt TEXT PRIMARY KEY NOT NULL)`)
	return err
}}}

type Link struct {
	Platform     string       `json:"platform"`
	SessionID    string       `json:"sessionId"`
	Directory    string       `json:"directory"`
	RemoteID     string       `json:"remoteId"`
	Remote       forge.Remote `json:"remote"`
	Number       int          `json:"number"`
	PR           forge.PR     `json:"pr"`
	Watching     bool         `json:"watching"`
	Snapshot     *Snapshot    `json:"-"`
	Pending      string       `json:"-"`
	Failures     int          `json:"-"`
	NextAt       int64        `json:"-"`
	CommentWakes int          `json:"-"`
	LastError    string       `json:"lastError,omitempty"`
	// MetadataUnavailable describes only the current list lookup, not the saved watch.
	MetadataUnavailable bool `json:"metadataUnavailable,omitempty"`
	// BackgroundTask is derived on read using the same lifecycle as BackgroundCounts.
	BackgroundTask bool `json:"backgroundTask,omitempty"`
	// Private durable fields are encoded separately, never sent to clients.
}

type persisted struct {
	Link
	Snapshot     *Snapshot
	Pending      string
	Failures     int
	NextAt       int64
	CommentWakes int
}

func (l Link) hasBackgroundTask() bool {
	return l.Watching || (l.Pending != "" && l.PR.Status != "merged" && l.PR.Status != "closed")
}

func (m *Module) put(ctx context.Context, l Link) error {
	if m.d.DB == nil {
		return sql.ErrConnDone
	}
	b, err := json.Marshal(persisted{l, l.Snapshot, l.Pending, l.Failures, l.NextAt, l.CommentWakes})
	if err != nil {
		return err
	}
	_, err = m.d.DB.SQL().ExecContext(ctx, `INSERT INTO session_pull_request VALUES(?,?,?,?,?,?) ON CONFLICT(platform,session_id,host,repo,number) DO UPDATE SET payload=excluded.payload`, l.Platform, l.SessionID, l.Remote.Host, l.Remote.Repo, l.Number, string(b))
	if err == nil && m.d.Changed != nil {
		m.d.Changed(l.Platform, l.SessionID)
	}
	return err
}

func (m *Module) links(ctx context.Context, platform, id string) ([]Link, error) {
	if m.d.DB == nil {
		return []Link{}, nil
	}
	if platform != "" {
		return m.queryLinksOn(ctx, m.d.DB.SQL(), " WHERE platform=? AND session_id=?", platform, id)
	}
	return m.queryLinksOn(ctx, m.d.DB.SQL(), "")
}

func (m *Module) readLinks(ctx context.Context, platform, id string) ([]Link, error) {
	if m.d.DB == nil {
		return []Link{}, nil
	}
	if platform != "" {
		return m.queryLinksOn(ctx, m.d.DB.ReadOnlySQL(), " WHERE platform=? AND session_id=?", platform, id)
	}
	return m.queryLinksOn(ctx, m.d.DB.ReadOnlySQL(), "")
}

func (m *Module) readPlatformLinks(ctx context.Context, platform string) ([]Link, error) {
	if m.d.DB == nil {
		return []Link{}, nil
	}
	return m.queryLinksOn(ctx, m.d.DB.ReadOnlySQL(), " WHERE platform=?", platform)
}

func (m *Module) queryLinksOn(ctx context.Context, db *sql.DB, where string, args ...any) ([]Link, error) {
	result := []Link{}
	if m.d.DB == nil || db == nil {
		return result, nil
	}
	query := `SELECT payload FROM session_pull_request` + where + ` ORDER BY host,repo,number,session_id`
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var p persisted
		if err := json.Unmarshal([]byte(raw), &p); err != nil {
			return nil, err
		}
		l := p.Link
		l.Snapshot, l.Pending, l.Failures, l.NextAt, l.CommentWakes = p.Snapshot, p.Pending, p.Failures, p.NextAt, p.CommentWakes
		l.BackgroundTask = l.hasBackgroundTask()
		result = append(result, l)
	}
	return result, rows.Err()
}

func (m *Module) remove(ctx context.Context, l Link) error {
	_, err := m.d.DB.SQL().ExecContext(ctx, `DELETE FROM session_pull_request WHERE platform=? AND session_id=? AND host=? AND repo=? AND number=?`, l.Platform, l.SessionID, l.Remote.Host, l.Remote.Repo, l.Number)
	if err == nil && m.d.Changed != nil {
		m.d.Changed(l.Platform, l.SessionID)
	}
	return err
}
