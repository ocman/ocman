// Package sidebar reads compact session browsing data. It never loads message
// payloads, accounting summaries or platform state during a request.
package sidebar

import (
	"cmp"
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"fmt"
	"net/url"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/sqliteutil"
	"modernc.org/sqlite"
)

var attached sync.Map

func init() {
	sqlite.RegisterConnectionHook(func(c sqlite.ExecQuerierContext, dsn string) error {
		path, ok := attached.Load(dsn)
		if !ok {
			return nil
		}
		_, err := c.ExecContext(context.Background(), `ATTACH DATABASE ? AS core`, []driver.NamedValue{{Ordinal: 1, Value: path.(string)}})
		return err
	})
}

type Scope struct {
	Owner, Platform, Source, Generation string
	RoutingKey                          string
	Scoped                              bool
	Sources                             []string
}
type Reader struct {
	db          *sql.DB
	dsn         string
	snapshots   func(bool) string
	archiveMode func(context.Context) (string, error)
}

// Open attaches both files read-only. Catalogue publication and purge checks
// remain authoritative rather than an eventually consistent duplicate.
func Open(history, core string) (*Reader, error) {
	if history == "" || core == "" {
		return nil, fmt.Errorf("sidebar: explicit database paths required")
	}
	history, err := filepath.Abs(history)
	if err != nil {
		return nil, err
	}
	core, err = filepath.Abs(core)
	if err != nil {
		return nil, err
	}
	u := url.URL{Scheme: "file", Path: history}
	coreURL := url.URL{Scheme: "file", Path: core, RawQuery: "mode=ro"}
	u.RawQuery = url.Values{"mode": {"ro"}, "sidebar_core": {core}, "sidebar_reader": {uuid.NewString()}, "_pragma": {"busy_timeout(1000)", "query_only(1)"}}.Encode()
	dsn := u.String()
	attached.Store(dsn, coreURL.String())
	conn, err := sqliteutil.OpenPool(dsn, "sidebar", sqliteutil.Pool{MaxOpen: 4, MaxIdle: 4})
	if err != nil {
		attached.Delete(dsn)
		return nil, err
	}
	return &Reader{db: conn, dsn: dsn}, nil
}

func (r *Reader) Close() error { err := r.db.Close(); attached.Delete(r.dsn); return err }

// WithArchiveResurfaceMode supplies the effective owner-local policy instead of
// the legacy SQL preference. Configure the reader before sharing it with callers.
func (r *Reader) WithArchiveResurfaceMode(load func(context.Context) (string, error)) *Reader {
	r.archiveMode = load
	return r
}

func (r *Reader) Sessions(ctx context.Context, scope Scope, q platforms.SidebarQuery) ([]db.Session, error) {
	return r.SessionsFor(ctx, []Scope{scope}, q)
}

func (r *Reader) SessionsFor(ctx context.Context, scopes []Scope, q platforms.SidebarQuery) ([]db.Session, error) {
	rows, err := r.sessionsFor(ctx, scopes, q, sessionStatement(q))
	if err != nil || !q.Sticky || q.Limit == 0 || q.Offset > 0 {
		return rows, err
	}
	all := q
	all.Limit, all.Offset = 0, 0
	sticky, err := r.sessionsFor(ctx, scopes, all, selectSticky)
	if err != nil {
		return nil, err
	}
	return mergeSticky(rows, sticky), nil
}

// mergeSticky adds sticky rows missing from a page and keeps recency order.
func mergeSticky(page, sticky []db.Session) []db.Session {
	seen := make(map[string]bool, len(page))
	for _, row := range page {
		seen[row.ID] = true
	}
	for _, row := range sticky {
		if !seen[row.ID] {
			page = append(page, row)
		}
	}
	slices.SortStableFunc(page, func(a, b db.Session) int {
		if c := cmp.Compare(b.TimeUpdated, a.TimeUpdated); c != 0 {
			return c
		}
		return cmp.Compare(a.ID, b.ID)
	})
	return page
}

func sessionStatement(q platforms.SidebarQuery) string {
	if q.Limit == 0 {
		if q.CleanupInventory {
			return selectCleanupInventory
		}
		return selectInventory
	}
	if q.Directory != "" {
		return selectDirectorySessions
	}
	return selectSessions
}

func (r *Reader) sessionsFor(ctx context.Context, scopes []Scope, q platforms.SidebarQuery, statement string) ([]db.Session, error) {
	if len(scopes) == 0 {
		return []db.Session{}, nil
	}
	scope := scopes[0]
	if scope.Owner == "" || scope.Platform == "" || q.Limit < 0 || q.Offset < 0 {
		return nil, fmt.Errorf("sidebar: invalid scope or page")
	}
	for _, other := range scopes {
		if other.Owner != scope.Owner || other.Platform == "" {
			return nil, fmt.Errorf("sidebar: mixed owner scope")
		}
	}
	if err := validateRoutingScopes(scopes); err != nil {
		return nil, err
	}
	raw, err := json.Marshal(scopes)
	if err != nil {
		return nil, err
	}
	included, err := json.Marshal(q.IncludeIDs)
	if err != nil {
		return nil, err
	}
	limit := q.Limit
	if limit == 0 {
		limit = -1
	}
	effectiveMode := "halt"
	if r.archiveMode != nil {
		value, err := r.archiveMode(ctx)
		if err != nil {
			return nil, fmt.Errorf("sidebar: loading archive resurfacing preference: %w", err)
		}
		if value == "activity" {
			effectiveMode = value
		}
	}
	args := []any{string(raw), string(included), time.Now().UnixMilli(), scope.Owner,
		q.Directory, q.Directory, q.Since, q.Since, q.Origin, q.Origin, q.OriginID, q.OriginID, limit, q.Offset}
	if statement == selectSticky {
		// The sticky CTE's parameter follows the observation CTE's.
		sticky, err := json.Marshal(q.StickyIDs)
		if err != nil {
			return nil, err
		}
		args = slices.Insert(args, 3, any(string(sticky)))
	}
	query, args := r.liveQuery(statement, args)
	rows, err := r.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []db.Session{}
	// Scan into one scratch row instead of allocating each row and its
	// scan destinations on the heap. The appended value owns its fields.
	var row db.Session
	var inferred, role, finish, lastError, liveStatus, mode string
	var archiveAt, projectArchiveAt int64
	var hasArchive, hasSeen, seenInterrupted bool
	for rows.Next() {
		row = db.Session{}
		if err := rows.Scan(&row.ID, &row.Platform, &row.ProjectID, &row.ParentID, &row.SourceChild, &row.Title, &row.Directory, &row.TimeCreated, &row.TimeUpdated, &row.LastMessageAt, &row.LastTurnCompletedAt, &row.LastUserPromptAt, &row.LastHaltAt, &row.Branch, &row.Origin, &row.OriginID,
			&row.RoutineID, &row.FactoryAttemptID, &inferred, &role, &finish, &lastError, &row.LastModel, &liveStatus, &row.ResetsAt, &row.LiveConnection, &row.PendingPermission, &row.PendingQuestion,
			&row.BackgroundTaskCount, &row.BackgroundServiceCount, &row.PinnedAt, &hasArchive, &archiveAt, &row.SnoozedUntil, &projectArchiveAt, &row.SeenTimeUpdated, &hasSeen, &seenInterrupted, &mode); err != nil {
			return nil, err
		}
		status := db.SessionStatus(inferred)
		switch status {
		case db.StatusBusy, db.StatusWaiting, db.StatusDone, db.StatusError, db.StatusInterrupted:
		default:
			status = db.InferStoredSessionStatus(role, finish, lastError)
		}
		row.Status = status
		platforms.OverlaySessionObservation(&row, &platforms.LiveState{Status: liveStatus, PendingPermission: row.PendingPermission, PendingQuestion: row.PendingQuestion, BackgroundTaskCount: row.BackgroundTaskCount, BackgroundServiceCount: row.BackgroundServiceCount}, row.LiveConnection)
		if r.archiveMode != nil {
			mode = effectiveMode
		}
		ApplyFlags(&row, Flags{Seen: hasSeen, SeenInterrupted: seenInterrupted, Archived: hasArchive, ArchivedAt: archiveAt, Mode: mode, ProjectArchivedAt: projectArchiveAt})
		row.RemoteID, row.RemoteName = "local", "This machine"
		out = append(out, row)
	}
	return out, rows.Err()
}
