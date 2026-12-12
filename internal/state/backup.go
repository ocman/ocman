package state

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/ocman/ocman/internal/sqliteutil"
	log "github.com/sirupsen/logrus"
)

// backupBeforeMigration snapshots the whole pending migration batch, which runs
// in one transaction. VACUUM INTO includes committed WAL data without copying
// live SQLite files. In-memory databases have no persistent state to protect.
func backupBeforeMigration(db *sql.DB, version int) error {
	return snapshotBeforeMigration(db, fmt.Sprintf("v%d-to-v%d", version, latestSchemaVersion))
}

// snapshotBeforeMigration saves the backup as <db>.backup-<label>-*.db.
func snapshotBeforeMigration(db *sql.DB, label string) error {
	var path string
	if err := db.QueryRow(`SELECT file FROM pragma_database_list WHERE name = 'main'`).Scan(&path); err != nil {
		return fmt.Errorf("finding database path: %w", err)
	}
	if path == "" {
		return nil
	}
	var backupPath string
	pattern := fmt.Sprintf("%s.backup-%s-*.tmp", filepath.Base(path), label)
	if err := sqliteutil.VacuumSnapshot(db, filepath.Dir(path), pattern, nil, func(tmp string) error {
		backupPath = strings.TrimSuffix(tmp, ".tmp") + ".db"
		return os.Rename(tmp, backupPath)
	}); err != nil {
		return err
	}
	log.WithFields(log.Fields{"path": backupPath, "migration": label}).Info("state: saved pre-migration backup")
	return nil
}
