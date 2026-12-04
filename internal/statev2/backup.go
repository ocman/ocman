package statev2

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	log "github.com/sirupsen/logrus"
)

// vacuumInto snapshots the database to dest; a test seam proves the abort
// edge that real disk failures take, which the file-permission helpers
// otherwise undo before the backup runs.
var vacuumInto = func(db *sql.DB, dest string) error {
	_, err := db.Exec(`VACUUM INTO ?`, dest)
	return err
}

var (
	sqlLineComment = regexp.MustCompile(`(?m)^\s*--.*$`)
	indexStatement = regexp.MustCompile(`(?is)^CREATE\s+INDEX\s`)
)

// indexOnlyMigration reports whether every statement of ddl creates a plain
// index. Such a migration adds no data and changes no row, so it needs no
// restore point. Statements are split on ';' without parsing SQL:
// a semicolon inside a string or trigger body leaves a fragment that does
// not match, which takes a backup. Only whole-line comments are removed, so
// a '--' literal cannot hide the rest of its line. Unique indexes constrain later writes and
// keep their backup.
func indexOnlyMigration(ddl string) bool {
	statements := 0
	for _, statement := range strings.Split(sqlLineComment.ReplaceAllString(ddl, ""), ";") {
		statement = strings.TrimSpace(statement)
		if statement == "" {
			continue
		}
		if !indexStatement.MatchString(statement + " ") {
			return false
		}
		statements++
	}
	return statements > 0
}

// backupBeforeUpgrade snapshots an existing store before its pending
// migrations apply, as the storage contract requires. VACUUM INTO writes a
// consistent database including committed WAL content, outside the migration
// transaction. Startup aborts when the snapshot cannot be created: an upgrade
// without its restore point must not begin. Fresh stores need none; they
// start at the current version. Index-only upgrades need none either: a
// whole-history copy of a large store would block startup for minutes to
// protect nothing.
func (d *DB) backupBeforeUpgrade() error {
	var version, appID int
	if err := d.db.QueryRow("PRAGMA application_id").Scan(&appID); err != nil {
		return err
	}
	if err := d.db.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	if appID != applicationID || version <= 0 || version >= len(migrations) {
		return nil
	}
	pending := migrations[version:]
	indexOnly := true
	for _, ddl := range pending {
		indexOnly = indexOnly && indexOnlyMigration(ddl)
	}
	if indexOnly {
		log.WithField("from", version).WithField("to", len(migrations)).
			Info("conversations: index-only upgrade; skipping pre-migration backup")
		return nil
	}
	stem := strings.TrimSuffix(filepath.Base(d.path), ".db")
	dest := filepath.Join(filepath.Dir(d.path), fmt.Sprintf("%s.backup-v%d-%d.db", stem, version, time.Now().UTC().UnixMilli()))
	if err := writeSnapshot(d.db, dest); err != nil {
		return fmt.Errorf("pre-migration backup for conversation history schema v%d: %w", version, err)
	}
	log.WithField("path", dest).Info("conversations: saved pre-migration backup")
	return nil
}

// writeSnapshot reserves an owner-only temporary file before SQLite writes
// any history into it, and publishes the finished copy under dest. A failed
// or interrupted copy never carries the restore-point name, and an existing
// snapshot is never overwritten.
func writeSnapshot(db *sql.DB, dest string) error {
	if _, err := os.Lstat(dest); err == nil {
		return fmt.Errorf("snapshot %s already exists", dest)
	} else if !os.IsNotExist(err) {
		return err
	}
	// The staging name stays short so it fits wherever the published name does.
	file, err := os.CreateTemp(filepath.Dir(dest), "statev2-backup-*.tmp")
	if err != nil {
		return fmt.Errorf("reserving snapshot: %w", err)
	}
	tmp := file.Name()
	published := false
	defer func() {
		_ = file.Close()
		if !published {
			_ = os.Remove(tmp)
		}
	}()
	// SQLite accepts an empty destination file for VACUUM INTO.
	if err := vacuumInto(db, tmp); err != nil {
		return err
	}
	if err := file.Sync(); err != nil {
		return fmt.Errorf("syncing snapshot: %w", err)
	}
	if err := file.Close(); err != nil {
		return fmt.Errorf("closing snapshot: %w", err)
	}
	if err := os.Link(tmp, dest); err != nil {
		return fmt.Errorf("publishing snapshot: %w", err)
	}
	published = true
	_ = os.Remove(tmp)
	return syncDir(filepath.Dir(dest))
}

func syncDir(path string) error {
	dir, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("opening snapshot directory: %w", err)
	}
	defer dir.Close()
	if err := dir.Sync(); err != nil {
		return fmt.Errorf("syncing snapshot directory: %w", err)
	}
	return nil
}
