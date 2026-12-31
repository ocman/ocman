// Package state is the writable ocman database (state.db): its core schema,
// migrations and queries, including tables used by feature modules.
package state

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"

	"github.com/XSAM/otelsql"
	"github.com/ocman/ocman/internal/sqliteutil"
	log "github.com/sirupsen/logrus"
	"go.opentelemetry.io/otel/attribute"
	semconv "go.opentelemetry.io/otel/semconv/v1.26.0"
	_ "modernc.org/sqlite"
)

// DB wraps the writable ocman state database. Methods are grouped by
// concern in sibling files (seen.go, archive.go, autoapprove.go,
// childsessions.go, favorites.go, pins.go, settings.go, auth.go,
// sharelinks.go, remote.go, identity.go, inbox.go); this file owns
// the connection lifecycle and shared helpers.
type DB struct {
	db *sql.DB
	// read is a small mode=ro pool over committed WAL snapshots; see reader.
	read    *sql.DB
	dataDir string
	// foreignKeys reports that the database was clean and enforcement on.
	foreignKeys bool
	// Shared by catalogue handles on this owner database.
	backgroundLifecycleRevision atomic.Uint64
	// ponytail: serialize plugin file changes per DB; shard by plugin if contention matters.
	pluginMu sync.Mutex
	// previewKeyMu serializes first-use generation of the preview credential key.
	previewKeyMu   sync.Mutex
	configSecretMu sync.Mutex
	// artifactMu orders blob writes, artifact inserts and blob GC so a delete
	// never removes a blob a concurrent create is about to reference.
	artifactMu     sync.Mutex
	worktreeLeases worktreeLeases
	// enabledPlatforms filters DefaultPlatform; see SetEnabledPlatforms.
	enabledPlatforms atomic.Pointer[func() []string]
	// managed is the hub snapshot layer of a remote-managed instance; nil
	// otherwise. See EnableManagedSettings.
	managed         atomic.Pointer[managedLayer]
	managedChanged  atomic.Pointer[func()]
	fileConfig      atomic.Pointer[fileConfig]
	autoApproveOnce sync.Once
	autoApproveGate chan struct{}
}

// DefaultDBPath returns OCMAN_STATE_DB when set, otherwise the default state path.
// Falls back to a relative path if the home directory cannot be determined.
func DefaultDBPath() string {
	if path := os.Getenv("OCMAN_STATE_DB"); path != "" {
		return path
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return filepath.Join(".local", "share", "ocman", "state.db")
	}
	return filepath.Join(home, ".local", "share", "ocman", "state.db")
}

// DefaultDataDir returns the ocman data directory (where state.db and
// content-addressed artifact payloads live). Mirrors DefaultDBPath.
func DefaultDataDir() string {
	return filepath.Dir(DefaultDBPath())
}

// Open opens the ocman state database and ensures the schema exists.
// Runs any pending migrations exactly once, the core sequence first and
// then each module schema in order; safe to call on every boot.
func Open(path string, modules ...ModuleSchema) (*DB, error) {
	if err := sqliteutil.SecurePaths(path, "state"); err != nil {
		return nil, err
	}

	// A literal # in a directory (including Go's unnamed subtests) would
	// otherwise truncate the SQLite URI and open a different database.
	uriPath := (&url.URL{Path: filepath.ToSlash(path)}).EscapedPath()
	dsn := fmt.Sprintf("file:%s?_busy_timeout=5000&_journal_mode=WAL&_pragma=synchronous(NORMAL)&_pragma=temp_store(MEMORY)&_pragma=cache_size(-16000)", uriPath)
	db, err := openStateSQL(dsn)
	if err != nil {
		return nil, err
	}

	stateDB := &DB{db: db, dataDir: filepath.Dir(path)}
	if err := stateDB.init(modules); err != nil {
		db.Close()
		return nil, err
	}
	// Migrations ran without enforcement. A clean database is reopened with
	// foreign_keys in the DSN, so every connection the pool ever opens
	// enforces it, not only the one the pragma was executed on.
	if stateDB.foreignKeys {
		enforced, err := openStateSQL(dsn + "&_pragma=foreign_keys(1)")
		if err != nil {
			db.Close()
			return nil, err
		}
		db.Close()
		db, stateDB.db = enforced, enforced
	}
	if err := sqliteutil.SecurePaths(path, "state"); err != nil {
		db.Close()
		return nil, err
	}
	// Readers share the writer's busy timeout and see only committed WAL
	// snapshots; query_only rejects a write routed here by mistake.
	read, err := sqliteutil.OpenPool(fmt.Sprintf("file:%s?mode=ro&_busy_timeout=5000&_pragma=query_only(1)&_pragma=temp_store(MEMORY)&_pragma=cache_size(-16000)", uriPath),
		"ocman", sqliteutil.Pool{MaxOpen: 4, MaxIdle: 4})
	if err != nil {
		db.Close()
		return nil, fmt.Errorf("opening state read pool: %w", err)
	}
	stateDB.read = read
	_, _ = otelsql.RegisterDBStatsMetrics(db,
		otelsql.WithAttributes(
			semconv.DBSystemSqlite,
			attribute.String("db.name", "ocman"),
		),
	)

	return stateDB, nil
}

// openStateSQL opens and pings one single-writer state handle.
func openStateSQL(dsn string) (*sql.DB, error) {
	db, err := sqliteutil.OpenPool(dsn, "ocman", sqliteutil.Pool{MaxOpen: 1, MaxIdle: 1})
	if err != nil {
		return nil, fmt.Errorf("opening state database: %w", err)
	}
	return db, nil
}

// init bootstraps the schema to latestSchemaVersion, then every module
// schema to its latest version. See migrate.go and module_schema.go.
func (d *DB) init(modules []ModuleSchema) error {
	if err := validateModuleSchemas(modules); err != nil {
		return err
	}
	if err := ensureSchemaVersionTable(d.db); err != nil {
		return err
	}
	before, err := currentSchemaVersion(d.db)
	if err != nil {
		return err
	}
	if err := migrate(d.db); err != nil {
		return err
	}
	if err := migrateModules(d.db, modules, before); err != nil {
		return err
	}
	d.foreignKeys = enableForeignKeysIfClean(d.db)
	return nil
}

// enableForeignKeysIfClean turns on SQLite's foreign-key enforcement,
// but only for a database that already satisfies its declared
// constraints. The pragma defaults OFF and nothing set it, so every
// REFERENCES clause in the workflow tables has been decorative; turning
// it on blindly would start failing writes on any existing database that
// already violates one. PRAGMA foreign_key_check answers that per
// machine, so each install decides for itself.
//
// Soft-fail throughout: enforcement is a safety net, never a reason to
// refuse to start.
//
// ponytail: a full check at every boot. It scans the FK-bearing tables
// (hundreds of rows in practice); gate it on a recorded schema version
// only if someone's database grows enough for it to show up at startup.
//
// The pragma is per-connection, so it reports whether the database is
// clean and Open reopens the handle with foreign_keys in the DSN. Handles
// wrapped directly in tests keep only the executed pragma.
func enableForeignKeysIfClean(db *sql.DB) bool {
	violations, err := foreignKeyViolations(db)
	if err != nil {
		log.WithError(err).Warn("state: checking foreign keys; leaving enforcement off")
		return false
	}
	if len(violations) > 0 {
		log.WithField("violations", violations).
			Warn("state: existing rows violate declared foreign keys; leaving enforcement off")
		return false
	}
	if _, err := db.Exec(`PRAGMA foreign_keys = ON`); err != nil {
		log.WithError(err).Warn("state: enabling foreign keys")
		return false
	}
	return true
}

// foreignKeyViolations returns "child -> parent" descriptions for every
// row that breaks a declared foreign key.
func foreignKeyViolations(db *sql.DB) ([]string, error) {
	rows, err := db.Query(`PRAGMA foreign_key_check`)
	if err != nil {
		return nil, fmt.Errorf("foreign_key_check: %w", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var table, parent string
		var rowid sql.NullInt64
		var fkID int
		if err := rows.Scan(&table, &rowid, &parent, &fkID); err != nil {
			return nil, fmt.Errorf("scanning foreign_key_check: %w", err)
		}
		out = append(out, table+" -> "+parent)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("reading foreign_key_check: %w", err)
	}
	return out, nil
}

// Close closes the state database.
func (d *DB) Close() error {
	var readErr error
	if d.read != nil {
		readErr = d.read.Close()
	}
	return errors.Join(readErr, d.db.Close())
}

// reader returns the read-only pool for methods that only read committed
// state. They must not queue behind the single writer connection, which a
// long write transaction (catalog reconcile, migrations, imports) holds.
// Never use it inside a write transaction or for read-modify-write logic;
// handles wrapped directly in tests fall back to the writer.
func (d *DB) reader() *sql.DB {
	if d.read != nil {
		return d.read
	}
	return d.db
}

// SizeBytes returns SQLite's current logical database size.
func (d *DB) SizeBytes(ctx context.Context) (int64, error) {
	return sqliteutil.SizeBytes(ctx, d.db, "state")
}

// Key identifies a session by its owning platform + session ID. Used
// as the map key for state lookups so two different platforms can
// share a session-id namespace without colliding.
type Key struct {
	Platform  string
	SessionID string
}

// BackgroundLifecycleRevision invalidates process-local catalogue snapshots.
// This does not track out-of-process writes to the state database.
func (d *DB) BackgroundLifecycleRevision() uint64 { return d.backgroundLifecycleRevision.Load() }

// InvalidateBackgroundLifecycles is called by the catalogue after a commit
// that can change the native-keyed override set.
func (d *DB) InvalidateBackgroundLifecycles() { d.backgroundLifecycleRevision.Add(1) }
