// Package antigravityhistory reads Antigravity's saved conversations without
// starting the CLI or loading a session into an execution process.
package antigravityhistory

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
)

const platformID = "antigravity"

// Index is bound to a native application data directory, not a running
// Antigravity process. The directory need not exist before first use.
type Index struct {
	root    string
	summary summaryCache
}

var _ platforms.SessionIdentityProbe = (*Index)(nil)

func NewIndex(root string) (*Index, error) {
	if !filepath.IsAbs(root) {
		return nil, errors.New("history requires an absolute Antigravity data directory")
	}
	resolved, err := resolveRoot(filepath.Clean(root))
	if err != nil {
		return nil, fmt.Errorf("resolving Antigravity history: %w", err)
	}
	return &Index{root: resolved}, nil
}

func (i *Index) HistoryIdentity(context.Context) (platforms.HistoryIdentity, error) {
	return platforms.HistoryIdentity{Platform: platformID, SourceKey: i.root, Name: "Antigravity"}, nil
}

func (i *Index) Available() bool {
	root, err := i.openRoot()
	if err != nil {
		return false
	}
	defer root.Close()
	info, err := root.Lstat(summaryPath)
	return err == nil && info.Mode().IsRegular()
}

func indexError(err error) error {
	if errors.Is(err, db.ErrHistoryChanged) {
		return err
	}
	return fmt.Errorf("%w: reading Antigravity conversation index: %w", platforms.ErrHistoryUnavailable, err)
}

func (i *Index) HistoryInventory(ctx context.Context) ([]db.HistoryEntry, error) {
	root, err := i.openRoot()
	if err != nil {
		return nil, indexError(err)
	}
	defer root.Close()
	conn, cleanup, err := i.openSummary(ctx, root)
	if err != nil {
		return nil, indexError(err)
	}
	defer cleanup()
	rows, err := conn.QueryContext(ctx, `SELECT conversation_id, CAST(last_modified_time AS TEXT)
		FROM conversation_summaries ORDER BY last_modified_time DESC, conversation_id`)
	if err != nil {
		return nil, indexError(err)
	}
	defer rows.Close()
	entries := []db.HistoryEntry{}
	for rows.Next() {
		var entry db.HistoryEntry
		var modified string
		if err := rows.Scan(&entry.ID, &modified); err != nil {
			return nil, indexError(err)
		}
		path, err := transcriptPath(entry.ID)
		if err != nil {
			return nil, indexError(err)
		}
		fp, err := fileFingerprint(root, path)
		if err != nil {
			return nil, indexError(err)
		}
		entry.Version = historyVersion(modified, fp)
		entries = append(entries, entry)
	}
	if err := rows.Err(); err != nil {
		return nil, indexError(err)
	}
	return entries, nil
}

func (i *Index) SessionIdentityMetadata(ctx context.Context, id string) (*db.Session, error) {
	root, err := i.openRoot()
	if err != nil {
		return nil, indexError(err)
	}
	defer root.Close()
	session, _, err := i.readMetadata(ctx, root, id)
	return session, err
}

func (i *Index) readMetadata(ctx context.Context, root *os.Root, id string) (*db.Session, string, error) {
	conn, cleanup, err := i.openSummary(ctx, root)
	if err != nil {
		return nil, "", indexError(err)
	}
	defer cleanup()
	session, _, modified, err := scanMetadata(conn.QueryRowContext(ctx, selectMetadata+` WHERE conversation_id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, "", platforms.ErrNotFound
	}
	if err != nil {
		return nil, "", indexError(err)
	}
	return session, modified, nil
}

// WorkspaceSessions lists every saved conversation once per workspace root, its
// own directory first. Unlike the display metadata it has to name additional
// roots too, because those directories are in use as well. It doesn't need the
// transcripts.
func (i *Index) WorkspaceSessions(ctx context.Context) ([]db.Session, error) {
	root, err := i.openRoot()
	if err != nil {
		return nil, indexError(err)
	}
	defer root.Close()
	conn, cleanup, err := i.openSummary(ctx, root)
	if err != nil {
		return nil, indexError(err)
	}
	defer cleanup()
	rows, err := conn.QueryContext(ctx, selectMetadata+` ORDER BY conversation_id`)
	if err != nil {
		return nil, indexError(err)
	}
	defer rows.Close()
	var out []db.Session
	for rows.Next() {
		session, workspaces, _, err := scanMetadata(rows)
		if err != nil {
			return nil, indexError(err)
		}
		out = append(out, *session)
		for _, uri := range workspaces[min(1, len(workspaces)):] {
			if session.Directory, err = localDirectory(uri); err != nil {
				return nil, indexError(err)
			}
			out = append(out, *session)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, indexError(err)
	}
	return out, nil
}

const selectMetadata = `SELECT conversation_id, title, preview, workspace_uris, parent_conversation_id,
	CAST(last_modified_time AS TEXT), CAST(last_user_input_time AS TEXT)
	FROM conversation_summaries`

func scanMetadata(row interface{ Scan(...any) error }) (session *db.Session, workspaces []string, modified string, err error) {
	session = &db.Session{Platform: platformID}
	var preview, rawWorkspaces, lastInput string
	if err := row.Scan(&session.ID, &session.Title, &preview, &rawWorkspaces, &session.ParentID, &modified, &lastInput); err != nil {
		return nil, nil, "", err
	}
	if session.Title == "" {
		session.Title = preview
	}
	if strings.TrimSpace(rawWorkspaces) != "" {
		if err := json.Unmarshal([]byte(rawWorkspaces), &workspaces); err != nil {
			return nil, nil, "", errors.New("invalid workspace URI list")
		}
	}
	// The first root is the session's workspace; later roots are additional
	// directories and must not be used to bind it to a different project.
	if len(workspaces) > 0 {
		if session.Directory, err = localDirectory(workspaces[0]); err != nil {
			return nil, nil, "", err
		}
	}
	if session.TimeUpdated, err = nativeTime(modified); err != nil {
		return nil, nil, "", err
	}
	if session.LastUserPromptAt, err = nativeTime(lastInput); err != nil {
		return nil, nil, "", err
	}
	return session, workspaces, modified, nil
}

func localDirectory(uri string) (string, error) {
	u, err := url.Parse(uri)
	if err != nil || u.Scheme != "file" || u.User != nil || (u.Host != "" && u.Host != "localhost") ||
		u.RawQuery != "" || u.Fragment != "" || !filepath.IsAbs(u.Path) || strings.ContainsRune(u.Path, 0) {
		return "", errors.New("workspace is not a local file URI")
	}
	return filepath.Clean(u.Path), nil
}

func nativeTime(raw string) (int64, error) {
	for _, layout := range []string{"2006-01-02 15:04:05Z07:00", time.RFC3339Nano} {
		if ts, err := time.Parse(layout, raw); err == nil {
			if ts.IsZero() {
				return 0, nil
			}
			return ts.UnixMilli(), nil
		}
	}
	return 0, errors.New("invalid conversation timestamp")
}
