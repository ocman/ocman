// Package prworkflow persists session PR links and opt-in background watches.
package prworkflow

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"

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
	Platform  string       `json:"platform"`
	SessionID string       `json:"sessionId"`
	Directory string       `json:"directory"`
	RemoteID  string       `json:"remoteId"`
	Remote    forge.Remote `json:"remote"`
	Number    int          `json:"number"`
	PR        forge.PR     `json:"pr"`
	Watching  bool         `json:"watching"`
	Snapshot  *Snapshot    `json:"-"`
	Pending   string       `json:"-"`
	// Notice identifies the pending occurrence. It moves with the row on a
	// switch and keys its delivery receipt, so equal text never aliases.
	Notice       string `json:"-"`
	Failures     int    `json:"-"`
	NextAt       int64  `json:"-"`
	CommentWakes int    `json:"-"`
	LastError    string `json:"lastError,omitempty"`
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
	Notice       string `json:",omitempty"`
	Failures     int
	NextAt       int64
	CommentWakes int
}

func (l Link) hasBackgroundTask() bool {
	return l.Watching || (l.Pending != "" && l.PR.Status != "merged" && l.PR.Status != "closed")
}

// errLinkGone reports that a link read earlier no longer exists under its key:
// it was unlinked, or a platform switch moved it to the conversation's new key.
var errLinkGone = errors.New("linked PR no longer stored under this session")

// put inserts or replaces a new link. Writing back a link read earlier uses
// update.
func (m *Module) put(ctx context.Context, l Link) error {
	return m.save(ctx, l, `INSERT INTO session_pull_request VALUES(?,?,?,?,?,?) ON CONFLICT(platform,session_id,host,repo,number) DO UPDATE SET payload=excluded.payload`)
}

// update writes back a link read earlier, only while its row still exists. A
// platform switch rekeys links in its own transaction without the module
// mutex, so a sweep holding an older snapshot across a forge read must not
// insert it again: that would restore a hidden watch under the retired key.
func (m *Module) update(ctx context.Context, l Link) error {
	return m.save(ctx, l, `UPDATE session_pull_request SET payload=?6 WHERE platform=?1 AND session_id=?2 AND host=?3 AND repo=?4 AND number=?5`)
}

// saveMergedLinks changes all matching rows on this owner in one transaction.
// Update by PR identity so links moved by a platform switch are included and
// session-specific fields, such as the checkout and Git remote, stay intact.
func (m *Module) saveMergedLinks(ctx context.Context, link Link, pr forge.PR) error {
	payload, err := json.Marshal(pr)
	if err != nil {
		return err
	}
	tx, err := m.d.DB.SQL().BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	// Legacy hub rows for remote sessions must reach their owners unchanged.
	// GitHub's ASCII owner and repository names are case-insensitive, but the
	// stored spelling remains part of each session's link key.
	const match = `host=?1 AND number=?3 AND json_extract(payload, '$.remoteId')='local'
		AND platform NOT GLOB 'r-?*:*' AND (repo=?2 OR (?1='github.com' AND repo=?2 COLLATE NOCASE))`
	host, repo, number := link.Remote.Host, link.Remote.Repo, link.Number
	if _, err := tx.ExecContext(ctx, `DELETE FROM pr_workflow_import WHERE receipt IN (
		SELECT ?4 || json_extract(payload, '$.Notice') FROM session_pull_request WHERE `+match+`
		AND json_extract(payload, '$.Notice') <> '')`, host, repo, number, noticeReceipt("")); err != nil {
		return err
	}
	rows, err := tx.QueryContext(ctx, `UPDATE session_pull_request SET payload=json_set(
		json_remove(payload, '$.Notice', '$.lastError', '$.backgroundTask', '$.metadataUnavailable'),
		'$.pr', json(?4), '$.watching', json('false'), '$.Snapshot', NULL, '$.Pending', '',
		'$.Failures', 0, '$.NextAt', 0, '$.CommentWakes', 0)
		WHERE `+match+` RETURNING platform, session_id`, host, repo, number, string(payload))
	if err != nil {
		return err
	}
	defer rows.Close()
	var sessions [][2]string
	for rows.Next() {
		var session [2]string
		if err := rows.Scan(&session[0], &session[1]); err != nil {
			return err
		}
		sessions = append(sessions, session)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if m.d.Changed != nil {
		for _, session := range sessions {
			m.d.Changed(session[0], session[1])
		}
	}
	return nil
}

func (m *Module) save(ctx context.Context, l Link, query string) error {
	if m.d.DB == nil {
		return sql.ErrConnDone
	}
	if l.Pending == "" {
		l.Notice = ""
	}
	b, err := json.Marshal(persisted{l, l.Snapshot, l.Pending, l.Notice, l.Failures, l.NextAt, l.CommentWakes})
	if err != nil {
		return err
	}
	err = m.retiringNotice(ctx, l, l.Notice, func(tx *sql.Tx) (sql.Result, error) {
		return tx.ExecContext(ctx, query, l.Platform, l.SessionID, l.Remote.Host, l.Remote.Repo, l.Number, string(b))
	})
	if err == nil && m.d.Changed != nil {
		m.d.Changed(l.Platform, l.SessionID)
	}
	return err
}

// retiringNotice runs write in one transaction with retiring the delivery
// receipt of the row's stored notice when write replaces or discards it. A
// write that changes no row keeps the receipt: the row moved with its notice.
func (m *Module) retiringNotice(ctx context.Context, l Link, keep string, write func(*sql.Tx) (sql.Result, error)) error {
	tx, err := m.d.DB.SQL().BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var stored string
	err = tx.QueryRowContext(ctx, `SELECT COALESCE(json_extract(payload, '$.Notice'), '') FROM session_pull_request WHERE platform=? AND session_id=? AND host=? AND repo=? AND number=?`, l.Platform, l.SessionID, l.Remote.Host, l.Remote.Repo, l.Number).Scan(&stored)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	result, err := write(tx)
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return errLinkGone
	}
	if stored != "" && stored != keep {
		if _, err := tx.ExecContext(ctx, `DELETE FROM pr_workflow_import WHERE receipt=?`, noticeReceipt(stored)); err != nil {
			return err
		}
	}
	return tx.Commit()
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
		l.Snapshot, l.Pending, l.Notice, l.Failures, l.NextAt, l.CommentWakes = p.Snapshot, p.Pending, p.Notice, p.Failures, p.NextAt, p.CommentWakes
		l.BackgroundTask = l.hasBackgroundTask()
		result = append(result, l)
	}
	return result, rows.Err()
}

func (m *Module) remove(ctx context.Context, l Link) error {
	err := m.retiringNotice(ctx, l, "", func(tx *sql.Tx) (sql.Result, error) {
		return tx.ExecContext(ctx, `DELETE FROM session_pull_request WHERE platform=? AND session_id=? AND host=? AND repo=? AND number=?`, l.Platform, l.SessionID, l.Remote.Host, l.Remote.Repo, l.Number)
	})
	if err == nil && m.d.Changed != nil {
		m.d.Changed(l.Platform, l.SessionID)
	}
	return err
}

// noticeReceipt shares the import receipt table; the prefix keeps the two
// receipt kinds apart.
func noticeReceipt(notice string) string {
	return "notice:" + notice
}

func newNotice() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func (m *Module) hasReceipt(ctx context.Context, receipt string) (bool, error) {
	if m.d.DB == nil {
		return false, sql.ErrConnDone
	}
	var found int
	err := m.d.DB.SQL().QueryRowContext(ctx, `SELECT 1 FROM pr_workflow_import WHERE receipt=?`, receipt).Scan(&found)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

func (m *Module) addReceipt(ctx context.Context, receipt string) error {
	_, err := m.d.DB.SQL().ExecContext(ctx, `INSERT INTO pr_workflow_import VALUES(?) ON CONFLICT DO NOTHING`, receipt)
	return err
}
