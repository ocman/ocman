package statev2

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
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

// downgradeToBefore reopens a populated store as if schema were still
// pending. Every later migration must be idempotent to replay.
func downgradeToBefore(t *testing.T, path, schema string) int {
	t.Helper()
	d, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	register(t, d, "first")
	commit(t, d, fixture("first"))
	version := migrationIndex(t, schema)
	if _, err := d.db.Exec(dropSessionMessages + `PRAGMA user_version=` + fmt.Sprint(version)); err != nil {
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
	from := downgradeToBefore(t, path, rawSweepProgressSchema)
	d, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	snapshots, err := filepath.Glob(filepath.Join(dir, "state_conv.backup-r*.db"))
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
	from := downgradeToBefore(t, path, rawSweepProgressSchema)
	original := copyDatabase
	copyDatabase = func(*sql.DB, string) error { return errors.New("snapshot write refused") }
	t.Cleanup(func() { copyDatabase = original })
	if _, err := Open(path); err == nil {
		t.Fatal("upgrade started without its restore point")
	}
	store := openReadonly(t, path)
	var got int
	if err := store.QueryRow("PRAGMA user_version").Scan(&got); err != nil || got != from {
		t.Fatalf("schema version after aborted upgrade = %d (%v), want %d", got, err, from)
	}
	copyDatabase = original
	d, err := Open(path)
	if err != nil {
		t.Fatalf("upgrade after restored backup: %v", err)
	}
	d.Close()
}

// TestUpgradeSkipsBackupWhenOnlyIndexesArePending keeps index-only upgrades
// from copying the whole history: an index adds no data and SQLite can drop
// it again, so the snapshot would only cost startup time and disk.
func TestUpgradeSkipsBackupWhenOnlyIndexesArePending(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "state_conv.db")
	version := downgradeToBefore(t, path, outboxRetentionSchema)
	// Later data migrations would rightly require a snapshot; upgrade only to
	// the index migration under test.
	shipped := migrations
	migrations = migrations[:version+1]
	t.Cleanup(func() { migrations = shipped })
	original := copyDatabase
	copyDatabase = func(*sql.DB, string) error { return errors.New("index-only upgrade took a snapshot") }
	t.Cleanup(func() { copyDatabase = original })
	d, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if snapshots, _ := filepath.Glob(filepath.Join(dir, "state_conv.backup-*")); len(snapshots) != 0 {
		t.Fatalf("index-only upgrade left snapshots %v", snapshots)
	}
	var indexes int
	if err := d.db.QueryRow(`SELECT count(*) FROM sqlite_master WHERE name='change_outbox_instance'`).Scan(&indexes); err != nil || indexes != 1 {
		t.Fatalf("index-only upgrade did not apply: indexes=%d %v", indexes, err)
	}
}

// TestUpgradeBackupIsPrivateWhileWritten proves the snapshot never exists
// with default permissions: the history copy is owner-only before SQLite
// writes the first page, and only a finished copy carries the .db name.
func TestUpgradeBackupIsPrivateWhileWritten(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "state_conv.db")
	downgradeToBefore(t, path, rawSweepProgressSchema)
	original := copyDatabase
	copyDatabase = func(db *sql.DB, dest string) error {
		info, err := os.Stat(dest)
		if err != nil {
			t.Errorf("snapshot target not reserved before writing: %v", err)
		} else if mode := info.Mode().Perm(); mode != 0o600 {
			t.Errorf("snapshot target mode while writing = %o, want 600", mode)
		}
		if filepath.Ext(dest) == ".db" {
			t.Errorf("in-progress snapshot %q carries the finished .db name", dest)
		}
		return original(db, dest)
	}
	t.Cleanup(func() { copyDatabase = original })
	d, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	snapshots, err := filepath.Glob(filepath.Join(dir, "state_conv.backup-*"))
	if err != nil || len(snapshots) != 1 || filepath.Ext(snapshots[0]) != ".db" {
		t.Fatalf("published snapshots = %v %v", snapshots, err)
	}
	info, err := os.Stat(snapshots[0])
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("published snapshot mode = %v (%v), want 600", info.Mode().Perm(), err)
	}
}

// TestUpgradeRemovesPartialBackupOnFailure keeps a failed snapshot from
// leaving a partial copy that looks like a restore point.
func TestUpgradeRemovesPartialBackupOnFailure(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "state_conv.db")
	downgradeToBefore(t, path, rawSweepProgressSchema)
	original := copyDatabase
	var staged string
	copyDatabase = func(_ *sql.DB, dest string) error {
		staged = dest
		if err := os.WriteFile(dest, []byte("partial"), 0o600); err != nil {
			t.Fatal(err)
		}
		return errors.New("disk full")
	}
	t.Cleanup(func() { copyDatabase = original })
	if _, err := Open(path); err == nil {
		t.Fatal("upgrade started without its restore point")
	}
	if staged == "" {
		t.Fatal("snapshot copy never ran")
	}
	if _, err := os.Stat(staged); !os.IsNotExist(err) {
		t.Fatalf("failed copy left its staging file %s (%v)", staged, err)
	}
	if leftovers, _ := filepath.Glob(filepath.Join(dir, "state_conv.backup-*")); len(leftovers) != 0 {
		t.Fatalf("failed snapshot left %v", leftovers)
	}
}

// TestRestoreFromUpgradeBackup follows a user going back: the backup replaces
// the store, holds the rows from before the upgrade, and upgrades again.
func TestRestoreFromUpgradeBackup(t *testing.T) {
	vacuum := func(db *sql.DB, dest string) error {
		_, err := db.Exec(`VACUUM INTO ?`, dest)
		return err
	}
	for name, copyFn := range map[string]func(*sql.DB, string) error{"default": copyDatabase, "vacuum": vacuum} {
		t.Run(name, func(t *testing.T) {
			original := copyDatabase
			copyDatabase = copyFn
			t.Cleanup(func() { copyDatabase = original })
			dir := t.TempDir()
			path := filepath.Join(dir, "state_conv.db")
			downgradeToBefore(t, path, rawSweepProgressSchema)
			d, err := Open(path)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := d.db.Exec(`DELETE FROM change_outbox`); err != nil {
				t.Fatal(err)
			}
			if err := d.Close(); err != nil {
				t.Fatal(err)
			}
			snapshots, err := filepath.Glob(filepath.Join(dir, "state_conv.backup-r*.db"))
			if err != nil || len(snapshots) != 1 {
				t.Fatalf("snapshots = %v %v", snapshots, err)
			}
			content, err := os.ReadFile(snapshots[0])
			if err != nil {
				t.Fatal(err)
			}
			restored := filepath.Join(t.TempDir(), "state_conv.db")
			if err := os.WriteFile(restored, content, 0o600); err != nil {
				t.Fatal(err)
			}
			d, err = Open(restored)
			if err != nil {
				t.Fatalf("opening the restored backup: %v", err)
			}
			defer d.Close()
			var outbox int
			var status string
			if err := d.db.QueryRow(`SELECT count(*) FROM change_outbox`).Scan(&outbox); err != nil || outbox != 1 {
				t.Fatalf("restored rows = %d (%v), want 1", outbox, err)
			}
			if err := d.db.QueryRow(`PRAGMA integrity_check`).Scan(&status); err != nil || status != "ok" {
				t.Fatalf("integrity = %q (%v)", status, err)
			}
		})
	}
}

func TestIndexOnlyMigration(t *testing.T) {
	for _, tc := range []struct {
		name string
		ddl  string
		want bool
	}{
		{"create index", `CREATE INDEX IF NOT EXISTS a ON t(x)`, true},
		{"comment and lower case", "-- why\ncreate index a on t(x);\n", true},
		{"dash literal cannot hide a table", `CREATE INDEX a ON t(x) WHERE y <> '--'; CREATE TABLE u(x)`, false},
		{"quoted semicolon fails safe", `CREATE INDEX b ON t(y) WHERE y <> ';'`, false},
		{"several indexes", "CREATE INDEX a ON t(x);\nCREATE INDEX IF NOT EXISTS b ON t(y);\n", true},
		{"drop may remove a unique index", `DROP INDEX IF EXISTS b`, false},
		{"unique index", `CREATE UNIQUE INDEX a ON t(x)`, false},
		{"table", `CREATE TABLE t(x)`, false},
		{"index then data", `CREATE INDEX a ON t(x); UPDATE t SET x=1`, false},
		{"trigger", `CREATE TRIGGER tr AFTER INSERT ON t BEGIN DELETE FROM t; END`, false},
		{"empty", "  ", false},
		{"index named like a table", `CREATE INDEX create_table ON t(x)`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := indexOnlyMigration(tc.ddl); got != tc.want {
				t.Fatalf("indexOnlyMigration(%q) = %v, want %v", tc.ddl, got, tc.want)
			}
		})
	}
	if !indexOnlyMigration(outboxRetentionSchema) {
		t.Fatal("outbox retention index must not require a snapshot")
	}
	if indexOnlyMigration(rawReplaySchema) {
		t.Fatal("a migration that creates a table requires a snapshot")
	}
}

func TestWriteSnapshotNeverOverwritesExistingSnapshot(t *testing.T) {
	dir := t.TempDir()
	d, err := Open(filepath.Join(dir, "state_conv.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	dest := filepath.Join(dir, "state_conv.backup-v1-1.db")
	if err := os.WriteFile(dest, []byte("earlier"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := writeSnapshot(d.db, dest); err == nil {
		t.Fatal("snapshot replaced an existing restore point")
	}
	if got, _ := os.ReadFile(dest); string(got) != "earlier" {
		t.Fatalf("existing snapshot changed to %q", got)
	}
	collision := filepath.Join(dir, "state_conv.backup-v1-2.db")
	original := copyDatabase
	copyDatabase = func(db *sql.DB, tmp string) error {
		if err := os.WriteFile(collision, []byte("racing"), 0o600); err != nil {
			t.Fatal(err)
		}
		return original(db, tmp)
	}
	t.Cleanup(func() { copyDatabase = original })
	if err := writeSnapshot(d.db, collision); err == nil {
		t.Fatal("publication replaced a snapshot created during the copy")
	}
	copyDatabase = original
	if got, _ := os.ReadFile(collision); string(got) != "racing" {
		t.Fatalf("snapshot created during the copy changed to %q", got)
	}
	if staged, _ := filepath.Glob(filepath.Join(dir, "*.tmp")); len(staged) != 0 {
		t.Fatalf("failed publication left staging files %v", staged)
	}
	if missing := filepath.Join(dir, "missing", "x.db"); writeSnapshot(d.db, missing) == nil {
		t.Fatal("snapshot into a missing directory succeeded")
	}
}

func TestUpgradeBothV32Layouts(t *testing.T) {
	for layout, drop := range map[string]string{
		"main":       "DROP TABLE tool_sweep_progress",
		"pre-rebase": "DROP INDEX analytics_retry_events",
	} {
		t.Run(layout, func(t *testing.T) {
			d := openTestDB(t)
			commit(t, d, fixture("first"))
			if _, err := d.db.Exec(drop + `; ` + dropSessionMessages + `PRAGMA user_version=32`); err != nil {
				t.Fatal(err)
			}
			if err := d.Close(); err != nil {
				t.Fatal(err)
			}
			upgraded, err := Open(d.path)
			if err != nil {
				t.Fatal(err)
			}
			defer upgraded.Close()
			var retries int
			if err := upgraded.reader().QueryRow(`SELECT count(*) FROM part INDEXED BY analytics_retry_events WHERE source_deleted=0 AND kind='retry'`).Scan(&retries); err != nil {
				t.Fatal(err)
			}
			if _, err := upgraded.SweepToolHistory(t.Context(), time.Now()); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// TestUpgradeBackupFitsNearLimitDatabaseName keeps staging from failing
// where the published snapshot name still fits: a 255-byte name limit is
// common, and the temporary name must not grow with the database name.
func TestUpgradeBackupFitsNearLimitDatabaseName(t *testing.T) {
	dir := t.TempDir()
	// stem + ".backup-r25-" + 13-digit milliseconds + ".db" = 247 bytes.
	stem := strings.Repeat("c", 247-len(".backup-r25-1796383500563.db"))
	path := filepath.Join(dir, stem+".db")
	if from := downgradeToBefore(t, path, rawSweepProgressSchema); from != 25 {
		t.Fatalf("fixture assumes v25, got v%d", from)
	}
	d, err := Open(path)
	if err != nil {
		t.Fatalf("backup-required upgrade with a near-limit name: %v", err)
	}
	defer d.Close()
	snapshots, err := filepath.Glob(filepath.Join(dir, stem+".backup-r25-*.db"))
	if err != nil || len(snapshots) != 1 || len(filepath.Base(snapshots[0])) != 247 {
		t.Fatalf("published snapshots = %v %v", snapshots, err)
	}
}
