package prworkflow

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/ocman/ocman/internal/forge"
	"github.com/ocman/ocman/internal/forge/forgehttp"
	log "github.com/sirupsen/logrus"
)

const (
	sidebarMetadataTTL   = time.Minute
	prStatusWriteTimeout = 100 * time.Millisecond
	prMergeWriteRetry    = 2 * time.Second
)

var errMetadataForgeUnavailable = errors.New("forge unavailable")

func createPRStatusCache(tx *sql.Tx) error {
	_, err := tx.Exec(`CREATE TABLE pr_status_cache (
		url TEXT PRIMARY KEY NOT NULL,
		status TEXT NOT NULL CHECK (status IN ('open', 'draft', 'closed', 'merged')),
		last_changed_at INTEGER NOT NULL,
		next_check_at INTEGER,
		metadata TEXT NOT NULL,
		CHECK ((status = 'merged') = (next_check_at IS NULL))
	)`)
	return err
}

// prStatusURL keys the cache by the linked forge identity, not a mutable URL
// returned by the forge or a particular checkout's remote name or transport.
func prStatusURL(l Link) string {
	repo := l.Remote.Repo
	path := "pulls"
	if l.Remote.Type == forge.RemoteTypeGitHub {
		repo = strings.ToLower(repo)
		path = "pull"
	}
	u := url.URL{Scheme: "https", Host: strings.ToLower(l.Remote.Host), Path: fmt.Sprintf("/%s/%s/%d", repo, path, l.Number)}
	return u.String()
}

type cachedPRStatus struct {
	pr   forge.PR
	next sql.NullInt64
}

func (e cachedPRStatus) fresh(now time.Time, force bool) bool {
	return !e.next.Valid || (!force && now.UnixMilli() < e.next.Int64)
}

// checked is when the entry was observed, or zero for a merge, which is final.
func (e cachedPRStatus) checked() time.Time {
	if !e.next.Valid {
		return time.Time{}
	}
	return time.UnixMilli(e.next.Int64).Add(-sidebarMetadataTTL)
}

func (m *Module) cachedPRStatus(ctx context.Context, l Link) (cachedPRStatus, bool) {
	if m.d.DB == nil {
		return cachedPRStatus{}, false
	}
	var entry cachedPRStatus
	var metadata, status string
	err := m.d.DB.ReadOnlySQL().QueryRowContext(ctx, `SELECT status, next_check_at, metadata FROM pr_status_cache WHERE url = ?`, prStatusURL(l)).Scan(&status, &entry.next, &metadata)
	if err == nil {
		err = json.Unmarshal([]byte(metadata), &entry.pr)
		entry.pr.Status = status
	}
	if err != nil {
		if !errors.Is(err, sql.ErrNoRows) {
			logPRStatusCache(ctx, l, "read", err)
		}
		return cachedPRStatus{}, false
	}
	return entry, true
}

// confirmedMerge returns the metadata a new link must start with: l's own,
// unless a merge was confirmed after it was read. Recording a merge updates
// only links that already exist. Caller holds m.mu.
func (m *Module) confirmedMerge(ctx context.Context, l Link) forge.PR {
	if entry, ok := m.cachedPRStatus(ctx, l); ok && entry.pr.Status == "merged" {
		return entry.pr
	}
	return l.PR
}

type statusExecer interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

// savePRStatus returns false if a confirmed merge or a newer observation won
// the race. Never replace a terminal status with a lagging response.
func savePRStatus(ctx context.Context, db statusExecer, l Link, pr forge.PR, checked time.Time) (bool, error) {
	var next any
	switch pr.Status {
	case "open", "draft", "closed":
		next = checked.Add(sidebarMetadataTTL).UnixMilli()
	case "merged":
	default:
		return true, nil
	}
	// Linked cards do not render the description. Keep it out of the
	// URL-keyed cache, which can outlive individual session links.
	pr.Body = ""
	metadata, err := json.Marshal(pr)
	if err != nil {
		return false, err
	}
	result, err := db.ExecContext(ctx, `INSERT INTO pr_status_cache (url, status, last_changed_at, next_check_at, metadata)
		VALUES (?, ?, ?, ?, ?) ON CONFLICT(url) DO UPDATE SET
		status = excluded.status,
		last_changed_at = CASE WHEN pr_status_cache.status <> excluded.status
			THEN MAX(pr_status_cache.last_changed_at, excluded.last_changed_at) ELSE pr_status_cache.last_changed_at END,
		next_check_at = excluded.next_check_at, metadata = excluded.metadata
		WHERE pr_status_cache.next_check_at IS NOT NULL
		AND (excluded.next_check_at IS NULL OR excluded.next_check_at >= pr_status_cache.next_check_at)`,
		prStatusURL(l), pr.Status, checked.UnixMilli(), next, string(metadata))
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	return n != 0, err
}

// lookupPRMetadata is for already-linked PRs. Force bypasses the mutable
// cache, never a confirmed merge. Mutations still verify against the forge.
func (m *Module) lookupPRMetadata(ctx context.Context, l Link, force bool) (forge.PR, error) {
	pr, _, err := m.lookupAdmittedPR(ctx, l, force, func() error { return nil })
	return pr, err
}

// observationTime stamps a forge read when its request is sent. It is strictly
// increasing at the cache's precision, so any two reads can be ordered.
func (m *Module) observationTime() time.Time {
	for {
		last, now := m.observed.Load(), m.now()
		if now.UnixMilli() <= last {
			now = time.UnixMilli(last + 1)
		}
		if m.observed.CompareAndSwap(last, now.UnixMilli()) {
			return now
		}
	}
}

// lookupAdmittedPR calls admit right before a forge request, after everything
// that can take time, and returns its error instead of sending the request. The
// returned time is when the PR was observed; saves must be ordered by it.
func (m *Module) lookupAdmittedPR(ctx context.Context, l Link, force bool, admit func() error) (forge.PR, time.Time, error) {
	if l.PR.Status == "merged" {
		return l.PR, m.now(), nil
	}
	if entry, ok := m.cachedPRStatus(ctx, l); ok && entry.fresh(m.now(), force) {
		return entry.pr, entry.checked(), nil
	}
	if m.d.ResolveForge == nil {
		return forge.PR{}, time.Time{}, errMetadataForgeUnavailable
	}
	f, ok := m.d.ResolveForge(l.Remote)
	if !ok {
		return forge.PR{}, time.Time{}, errMetadataForgeUnavailable
	}
	if err := admit(); err != nil {
		return forge.PR{}, time.Time{}, err
	}
	checked := m.observationTime()
	pr, err := f.LookupPR(forgehttp.WithFreshReads(ctx), l.Remote.Repo, l.Number)
	if err != nil || m.d.DB == nil {
		return pr, checked, err
	}
	// An opportunistic cache write must not hold up the response if another
	// operation owns the single SQLite writer. Explicit merges write in their
	// own transaction instead.
	writeCtx, cancel := context.WithTimeout(ctx, prStatusWriteTimeout)
	saved, err := savePRStatus(writeCtx, m.d.DB.SQL(), l, pr, checked)
	cancel()
	if pr.Status == "merged" && errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil {
		// Keep the observation while waiting for the writer, instead of
		// reading the forge again. Sidebar workers can finish after the UI
		// has returned its last-known status.
		retryCtx, cancel := context.WithTimeout(ctx, prMergeWriteRetry)
		saved, err = savePRStatus(retryCtx, m.d.DB.SQL(), l, pr, checked)
		cancel()
	}
	if err != nil {
		if pr.Status == "merged" {
			logPRStatusCache(ctx, l, "save confirmed merge in", err)
			return forge.PR{}, checked, fmt.Errorf("persist merged PR status: %w", err)
		}
		if !errors.Is(err, context.DeadlineExceeded) {
			logPRStatusCache(ctx, l, "write", err)
		}
	} else if !saved {
		if entry, ok := m.cachedPRStatus(ctx, l); ok && !entry.next.Valid {
			return entry.pr, checked, nil
		}
	}
	return pr, checked, nil
}

func logPRStatusCache(ctx context.Context, l Link, op string, err error) {
	if ctx.Err() == nil {
		log.WithError(err).WithField("url", prStatusURL(l)).Warn(op + " PR status cache")
	}
}
