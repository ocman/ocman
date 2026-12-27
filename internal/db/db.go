// Package db holds read-only OpenCode database queries, analytics queries and
// the shared session row types and status rules.
package db

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"sync/atomic"
	"time"

	"github.com/XSAM/otelsql"
	"go.opentelemetry.io/otel/attribute"
	semconv "go.opentelemetry.io/otel/semconv/v1.26.0"
	_ "modernc.org/sqlite"

	"github.com/ocman/ocman/internal/sqliteutil"
	"github.com/ocman/ocman/internal/telemetry"
)

// DB wraps the SQLite connection.
type DB struct {
	db           *sql.DB
	historyScope *historyScopeValidation
	// instances are the sources a history reader covers.
	instances []string
	// snapshot binds a history reader's queries to one read transaction.
	snapshot *sql.Tx
	// revision is the change_outbox high-water mark of snapshot, when
	// revisionKnown; it keys cached dashboard windows.
	revision      int64
	revisionKnown bool
	// sessionTotals is true when the session table carries OpenCode's
	// denormalised cost/tokens_input/tokens_output columns, letting the
	// session list skip re-aggregating every message blob.
	sessionTotals bool
	// v2 is true when connections get the v1-named views over OpenCode
	// v2's schema (v2views.go). Only Open sets it; OpenReadWrite test
	// fixtures read their own tables.
	v2 bool
	// schemaV2 latches once the physical database is seen migrated to the
	// v2 schema; OpenCode never migrates back. Shared by snapshot copies.
	schemaV2 *atomic.Bool
}

// historyV2 reports whether the physical database uses the OpenCode v2
// schema. OpenCode migrates an older database when its server first starts,
// so readers of native v2 tables check the file until it has.
func (d *DB) historyV2(ctx context.Context) (bool, error) {
	if !d.v2 || d.schemaV2 == nil {
		return false, nil
	}
	if d.schemaV2.Load() {
		return true, nil
	}
	var n int
	if err := d.db.QueryRowContext(ctx, `SELECT count(*) FROM main.sqlite_master
		WHERE type='table' AND name IN ('session_v2','session_message')`).Scan(&n); err != nil {
		return false, err
	}
	if n == 2 {
		d.schemaV2.Store(true)
	}
	return n == 2, nil
}

type querier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// reads is the primary read handle: the bound snapshot, else the pool.
func (d *DB) reads() querier {
	if d.snapshot != nil {
		return d.snapshot
	}
	return d.db
}

// detectSessionTotals probes the session schema once. Older OpenCode
// databases predate the denormalised total columns; the list query then
// falls back to aggregating messages.
func (d *DB) detectSessionTotals() {
	rows, err := d.db.Query(`PRAGMA table_info(session)`)
	if err != nil {
		return
	}
	defer rows.Close()
	have := map[string]bool{}
	for rows.Next() {
		var cid int
		var name, typ string
		var notNull, pk int
		var dflt any
		if err := rows.Scan(&cid, &name, &typ, &notNull, &dflt, &pk); err != nil {
			return
		}
		have[name] = true
	}
	d.sessionTotals = have["cost"] && have["tokens_input"] && have["tokens_output"]
}

// Connection-pool tuning constants for the read-only handle.
//
// Why a small bounded pool? OpenCode owns the database; ocman only
// reads from it. database/sql's default behaviour is "open as many
// connections as concurrent callers ask for", which under the
// dashboard's polling load can produce a lot of long-running
// transactions in WAL mode. Each transaction pins the read pointer
// and prevents the WAL from being checkpointed back into the main
// database file — the WAL grows, OpenCode's own queries get slower,
// and on macOS the resulting mmap pressure can stall the parent
// process for seconds at a time.
//
// 4 is plenty for ocman's read-bursty workload: a typical request
// runs 1–3 queries sequentially per goroutine, and request
// concurrency on a localhost-only dashboard rarely exceeds a handful.
// If `db.Stats().WaitCount` ever climbs in production we can bump
// this; it's instrumented in /api/system/stats.
const (
	maxOpenReadConns = 4
	maxIdleReadConns = 2

	// connMaxLifetime forces handles to be recycled even when idle
	// stays warm. Recycling drops the underlying SQLite connection
	// and its mmap region, providing a periodic safety valve in
	// case something downstream leaks a transaction.
	connMaxLifetime = 5 * time.Minute

	// connMaxIdleTime closes idle handles between dashboard polls
	// when the user steps away. Without this, two SQLite connections
	// would stay open forever holding file handles and mmap regions.
	connMaxIdleTime = 1 * time.Minute
)

var readPool = sqliteutil.Pool{
	MaxOpen: maxOpenReadConns, MaxIdle: maxIdleReadConns,
	MaxLifetime: connMaxLifetime, MaxIdleTime: connMaxIdleTime,
}

// DefaultDBPath returns the default path to the OpenCode database.
// Falls back to a relative path if the home directory cannot be determined.
func DefaultDBPath() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return filepath.Join(".local", "share", "opencode", "opencode.db")
	}
	return filepath.Join(home, ".local", "share", "opencode", "opencode.db")
}

// Open opens the OpenCode database in read-only mode with a bounded
// connection pool.
//
// DSN flags:
//   - mode=ro          opens the file read-only at the OS level; every
//     write to it fails with SQLITE_READONLY.
//   - _busy_timeout=5000 wait politely for up to 5 s if a checkpoint
//     or backup briefly contends with us, instead of failing
//     SQLITE_BUSY straight away.
//
// modernc.org/sqlite >= 1.60 applies mattn-style keys it used to ignore,
// so two are deliberately absent: _journal_mode (it belongs to OpenCode's
// writer; setting WAL on a non-WAL file fails a read-only open) and
// _query_only (it would forbid the TEMP views the v2 reader creates;
// mode=ro already keeps the file untouched).
//
// The pool is capped (see maxOpenReadConns / maxIdleReadConns) so
// ocman can't accidentally hold dozens of long-running read
// transactions, which would prevent OpenCode from checkpointing the
// WAL.
func Open(path string) (*DB, error) {
	dsn := fmt.Sprintf("file:%s?mode=ro&_busy_timeout=5000", path)
	useV2Views(dsn)
	// otelsql.Open wraps the underlying sqlite3 driver so every
	// database/sql operation produces a span and increments the
	// latency histogram with query fingerprints. When telemetry is
	// disabled the global TracerProvider/MeterProvider are no-ops.
	db, err := sqliteutil.OpenPool(dsn, "opencode", readPool)
	if err != nil {
		return nil, fmt.Errorf("opening database: %w", err)
	}
	// Best-effort: register pool stats as OTel metrics. The error is
	// only meaningful when telemetry is wired up; ignoring it here
	// keeps the no-op path silent.
	_, _ = otelsql.RegisterDBStatsMetrics(db,
		otelsql.WithAttributes(
			semconv.DBSystemSqlite,
			attribute.String("db.name", "opencode"),
		),
	)
	d := &DB{db: db, v2: true, schemaV2: new(atomic.Bool)}
	d.detectSessionTotals()
	return d, nil
}

// V2 reports whether the database is read through the OpenCode v2 views:
// it was opened with Open and the physical database uses the v2 schema.
func (d *DB) V2() bool {
	ok, _ := d.historyV2(context.Background())
	return ok
}

// HasOpenCodeSchema reports whether the source has either supported physical
// history schema. A SQLite file can open successfully before OpenCode has
// created any tables; it must not be registered as a usable platform then.
func (d *DB) HasOpenCodeSchema(ctx context.Context) (bool, error) {
	var legacy, current int
	err := d.db.QueryRowContext(ctx, `SELECT
		count(*) FILTER (WHERE name IN ('session', 'message', 'part')),
		count(*) FILTER (WHERE name IN ('session_v2', 'session_message'))
		FROM main.sqlite_master WHERE type = 'table'`).Scan(&legacy, &current)
	return legacy == 3 || current == 2, err
}

// OpenReadWrite opens the database in read-write mode. This is intended for
// test setup where schema creation must happen before read-only access.
func OpenReadWrite(path string) (*DB, error) {
	dsn := fmt.Sprintf("file:%s?_journal_mode=WAL", path)
	db, err := telemetry.OpenSQL(dsn, "opencode-rw")
	if err != nil {
		return nil, fmt.Errorf("opening database: %w", err)
	}
	if err := db.Ping(); err != nil {
		db.Close()
		return nil, fmt.Errorf("pinging database: %w", err)
	}
	d := &DB{db: db}
	d.detectSessionTotals()
	return d, nil
}

// Close closes the database.
func (d *DB) Close() error {
	return d.db.Close()
}

// Stats returns the underlying database/sql connection-pool stats.
// Surfaced via /api/system/stats so an operator can see at a glance
// whether ocman is throttling on the pool cap (WaitCount climbing)
// or holding stale handles (Idle close to MaxOpen for long periods).
//
// Returning the stdlib type directly avoids re-modelling fields the
// caller would just unmarshal back into the same shape.
func (d *DB) Stats() sql.DBStats {
	return d.db.Stats()
}
