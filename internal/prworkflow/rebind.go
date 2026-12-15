package prworkflow

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
)

// Rebind moves the links of a switched conversation's executions to its public
// ID on the active platform. Lookups by the conversation's projected row then
// keep finding them, and watches follow the conversation rather than a
// retired execution. A watch on any execution keeps the merged link watching.
func (m *Module) Rebind(ctx context.Context, root, platform string, ids []string) error {
	if m.d.DB == nil || len(ids) == 0 {
		return nil
	}
	tx, err := m.d.DB.SQL().BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	rows, err := tx.QueryContext(ctx, `SELECT payload FROM session_pull_request WHERE session_id IN (?`+strings.Repeat(",?", len(ids)-1)+`)`, args...)
	if err != nil {
		return err
	}
	var links []persisted
	for rows.Next() {
		var payload string
		var p persisted
		if err := rows.Scan(&payload); err != nil {
			rows.Close()
			return err
		}
		if err := json.Unmarshal([]byte(payload), &p); err != nil {
			rows.Close()
			return err
		}
		links = append(links, p)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	moved := false
	for _, p := range links {
		if p.Platform == platform && p.SessionID == root {
			continue
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM session_pull_request WHERE platform=? AND session_id=? AND host=? AND repo=? AND number=?`, p.Platform, p.SessionID, p.Remote.Host, p.Remote.Repo, p.Number); err != nil {
			return err
		}
		p.Platform, p.SessionID = platform, root
		var existing string
		err := tx.QueryRowContext(ctx, `SELECT payload FROM session_pull_request WHERE platform=? AND session_id=? AND host=? AND repo=? AND number=?`, platform, root, p.Remote.Host, p.Remote.Repo, p.Number).Scan(&existing)
		if err == nil {
			var kept persisted
			if json.Unmarshal([]byte(existing), &kept) == nil && (kept.Watching || !p.Watching) {
				continue
			}
		} else if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		b, err := json.Marshal(p)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO session_pull_request VALUES(?,?,?,?,?,?) ON CONFLICT(platform,session_id,host,repo,number) DO UPDATE SET payload=excluded.payload`, platform, root, p.Remote.Host, p.Remote.Repo, p.Number, string(b)); err != nil {
			return err
		}
		moved = true
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if moved && m.d.Changed != nil {
		m.d.Changed(platform, root)
	}
	return nil
}
