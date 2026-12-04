package statev2

import (
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"testing"
)

// openReadonly reads a snapshot without this package's migration pass,
// which would otherwise upgrade the file being verified.
func openReadonly(t *testing.T, path string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+path+"?mode=ro&_pragma=busy_timeout(1000)")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func downgradeToBeforeLastMigration(t *testing.T, path string) int {
	t.Helper()
	d, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	register(t, d, "first")
	commit(t, d, fixture("first"))
	version := migrationIndex(t, outboxRetentionSchema)
	if _, err := d.db.Exec(`PRAGMA user_version=` + fmt.Sprint(version)); err != nil {
		t.Fatal(err)
	}
	d.Close()
	return version
}

// TestUpgradeSnapshotsExistingStoreBeforeMigrations pins the storage
// contract: an existing store gets a consistent, version-tagged restore
// point before any pending migration applies.
func TestUpgradeSnapshotsExistingStoreBeforeMigrations(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "state_conv.db")
	from := downgradeToBeforeLastMigration(t, path)
	d, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	snapshots, err := filepath.Glob(filepath.Join(dir, "state_conv.backup-v*.db"))
	if err != nil || len(snapshots) != 1 {
		t.Fatalf("backup snapshots = %v %v", snapshots, err)
	}
	backup := openReadonly(t, snapshots[0])
	var got int
	if err := backup.QueryRow("PRAGMA user_version").Scan(&got); err != nil || got != from {
		t.Fatalf("backup schema version = %d (%v), want %d", got, err, from)
	}
	var outbox int
	if err := backup.QueryRow(`SELECT count(*) FROM change_outbox`).Scan(&outbox); err != nil || outbox != 1 {
		t.Fatalf("backup history rows = %d (%v)", outbox, err)
	}
	var indexes int
	if err := d.db.QueryRow(`SELECT count(*) FROM sqlite_master WHERE name='change_outbox_instance'`).Scan(&indexes); err != nil || indexes != 1 {
		t.Fatalf("live store did not upgrade in place: indexes=%d %v", indexes, err)
	}
}

// TestUpgradeAbortsWhenBackupCannotBeCreated proves the abort edge: when the
// snapshot fails to be written, no migration applies and the stored schema
// version stands.
func TestUpgradeAbortsWhenBackupCannotBeCreated(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state_conv.db")
	from := downgradeToBeforeLastMigration(t, path)
	original := vacuumInto
	vacuumInto = func(*sql.DB, string) error { return errors.New("snapshot write refused") }
	t.Cleanup(func() { vacuumInto = original })
	if _, err := Open(path); err == nil {
		t.Fatal("upgrade started without its restore point")
	}
	store := openReadonly(t, path)
	var got int
	if err := store.QueryRow("PRAGMA user_version").Scan(&got); err != nil || got != from {
		t.Fatalf("schema version after aborted upgrade = %d (%v), want %d", got, err, from)
	}
	vacuumInto = original
	d, err := Open(path)
	if err != nil {
		t.Fatalf("upgrade after restored backup: %v", err)
	}
	d.Close()
}
