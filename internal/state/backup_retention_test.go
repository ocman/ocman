package state

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func retentionDB(t *testing.T) (*DB, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "state.db")
	d, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	return d, path
}

// agedBackup takes a real backup and dates it age before now.
func agedBackup(t *testing.T, d *DB, label string, age time.Duration) string {
	t.Helper()
	pattern := filepath.Join(d.dataDir, "state.db.backup-"+label+"-*.db")
	before, _ := filepath.Glob(pattern)
	if err := snapshotBeforeMigration(d.db, label); err != nil {
		t.Fatal(err)
	}
	after, _ := filepath.Glob(pattern)
	for _, path := range after {
		if !slices.Contains(before, path) {
			setAge(t, path, age)
			return path
		}
	}
	t.Fatalf("no new %s backup", label)
	return ""
}

func setAge(t *testing.T, path string, age time.Duration) {
	t.Helper()
	at := time.Now().Add(-age)
	if err := os.Chtimes(path, at, at); err != nil {
		t.Fatal(err)
	}
}

// fiveBackups returns backups newest first, covering every generated label.
func fiveBackups(t *testing.T, d *DB) []string {
	t.Helper()
	var out []string
	for i, label := range []string{
		fmt.Sprintf("v%d-modules", latestSchemaVersion),
		"canonical-session-keys",
		"feature-session-keys",
		fmt.Sprintf("v%d-to-v%d", latestSchemaVersion, latestSchemaVersion+1),
		"canonical-session-keys",
	} {
		out = append(out, agedBackup(t, d, label, time.Duration(i+1)*time.Hour))
	}
	return out
}

func wantFiles(t *testing.T, present bool, paths ...string) {
	t.Helper()
	for _, path := range paths {
		if _, err := os.Lstat(path); (err == nil) != present {
			t.Errorf("%s: present = %v (%v), want %v", filepath.Base(path), err == nil, err, present)
		}
	}
}

func TestRotateBackupsKeepsNewestThreeByModificationTime(t *testing.T) {
	d, path := retentionDB(t)
	backups := fiveBackups(t, d)
	// Reverse the ages so neither names nor creation order can explain the result.
	for i, backup := range backups {
		setAge(t, backup, time.Duration(10-i)*time.Hour)
	}
	if err := d.RotateBackups(t.Context()); err != nil {
		t.Fatal(err)
	}
	wantFiles(t, false, backups[:2]...)
	wantFiles(t, true, backups[2:]...)
	wantFiles(t, true, path, path+"-wal", path+"-shm")
	// Three remain, so another run has nothing to do.
	if err := d.RotateBackups(t.Context()); err != nil {
		t.Fatal(err)
	}
	wantFiles(t, true, backups[2:]...)
}

func TestRotateBackupsIgnoresLookalikes(t *testing.T) {
	d, path := retentionDB(t)
	backups := fiveBackups(t, d)
	data, err := os.ReadFile(backups[0])
	if err != nil {
		t.Fatal(err)
	}
	generated := fmt.Sprintf(".backup-v%d-modules-", latestSchemaVersion)
	var lookalikes []string
	for _, name := range []string{
		"state.db.before-v50-rollback-20260901230922.db",
		"state.pre-inbox-repair.20260916-222959.db",
		"state.db" + generated + "mine.db",
		"state.db" + generated + "123.db.keep",
		"state.db" + generated + "123.tmp",
		"state.db" + generated + "123.db-wal",
		"state.db.backup-before-upgrade-123.db",
		"state.db.backup-v1-to-latest-123.db",
		"state.db.backup-123.db",
		"my-state.db" + generated + "123.db",
		"stateXdb" + generated + "123.db",
		"other.db" + generated + "123.db",
		"state_conv.backup-r25-1796383500563.db",
		filepath.Join("backups", "state.db"+generated+"123.db"),
	} {
		file := filepath.Join(d.dataDir, name)
		if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, data, 0o600); err != nil {
			t.Fatal(err)
		}
		setAge(t, file, 1000*time.Hour)
		lookalikes = append(lookalikes, file)
	}
	// A matching name that is not a regular file is neither deleted nor followed.
	link, dir := path+generated+"456.db", path+generated+"789.db"
	if err := os.Symlink(lookalikes[0], link); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := d.RotateBackups(t.Context()); err != nil {
		t.Fatal(err)
	}
	wantFiles(t, false, backups[3:]...)
	wantFiles(t, true, backups[:3]...)
	wantFiles(t, true, append(lookalikes, link, dir, path)...)
}

func TestRotateBackupsRequiresReadableNewest(t *testing.T) {
	for name, damage := range map[string]func(*testing.T, string){
		"corrupt": func(t *testing.T, path string) {
			if err := os.WriteFile(path, []byte("not a database"), 0o600); err != nil {
				t.Fatal(err)
			}
		},
		// The header and schema still read; only the integrity check notices.
		"damaged page": func(t *testing.T, path string) {
			db, err := sql.Open("sqlite", path)
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			var page, size int64
			if err := db.QueryRow(`SELECT rootpage, (SELECT page_size FROM pragma_page_size) FROM sqlite_master WHERE name = 'archived_session'`).Scan(&page, &size); err != nil {
				t.Fatal(err)
			}
			file, err := os.OpenFile(path, os.O_RDWR, 0)
			if err != nil {
				t.Fatal(err)
			}
			defer file.Close()
			if _, err := file.WriteAt(slices.Repeat([]byte{0xff}, int(size)), (page-1)*size); err != nil {
				t.Fatal(err)
			}
		},
		"in use": func(t *testing.T, path string) {
			if err := os.WriteFile(path+"-wal", nil, 0o600); err != nil {
				t.Fatal(err)
			}
		},
		"other schema": func(t *testing.T, path string) { setBackupVersion(t, path, latestSchemaVersion+5) },
	} {
		t.Run(name, func(t *testing.T) {
			d, _ := retentionDB(t)
			backups := fiveBackups(t, d)
			damage(t, backups[0])
			setAge(t, backups[0], time.Hour)
			if err := d.RotateBackups(t.Context()); err == nil {
				t.Error("rotated behind an unverified newest backup")
			}
			wantFiles(t, true, backups...)
		})
	}
}

func setBackupVersion(t *testing.T, path string, version int) {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`INSERT INTO schema_version (version, applied_at) VALUES (?, 0)`, version); err != nil {
		t.Fatal(err)
	}
}

// Each old copy must itself be the backup its name claims, and one that
// cannot be deleted does not stop the others.
func TestRotateBackupsSkipsUnverifiedOldBackups(t *testing.T) {
	d, _ := retentionDB(t)
	backups := fiveBackups(t, d)
	unreadable := agedBackup(t, d, "canonical-session-keys", 20*time.Hour)
	if err := os.WriteFile(unreadable, []byte("something else"), 0o600); err != nil {
		t.Fatal(err)
	}
	setAge(t, unreadable, 20*time.Hour)
	inUse := agedBackup(t, d, "canonical-session-keys", 21*time.Hour)
	if err := os.WriteFile(inUse+"-wal", nil, 0o600); err != nil {
		t.Fatal(err)
	}
	// Restored and upgraded in place: it no longer matches its label.
	upgraded := agedBackup(t, d, fmt.Sprintf("v%d-modules", latestSchemaVersion), 22*time.Hour)
	setBackupVersion(t, upgraded, latestSchemaVersion+1)
	setAge(t, upgraded, 22*time.Hour)
	last := agedBackup(t, d, "feature-session-keys", 23*time.Hour)
	if err := d.RotateBackups(t.Context()); err == nil {
		t.Error("skipped backups were not reported")
	}
	wantFiles(t, true, unreadable, inUse, upgraded)
	wantFiles(t, false, backups[3], backups[4], last)
	wantFiles(t, true, backups[:3]...)
}

// After restoring an older schema, the newest backup does not supersede
// copies from the newer one.
func TestRotateBackupsKeepsNewerSchema(t *testing.T) {
	d, _ := retentionDB(t)
	backups := fiveBackups(t, d)
	setBackupVersion(t, backups[4], latestSchemaVersion+1)
	setAge(t, backups[4], 5*time.Hour)
	if err := d.RotateBackups(t.Context()); err != nil {
		t.Fatal(err)
	}
	wantFiles(t, false, backups[3])
	wantFiles(t, true, backups[4])
}

func TestRotateBackupsReportsFailedDeletion(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	d, _ := retentionDB(t)
	backups := fiveBackups(t, d)
	if err := os.Chmod(d.dataDir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(d.dataDir, 0o700) })
	if err := d.RotateBackups(t.Context()); err == nil {
		t.Error("failed deletion was not reported")
	}
	wantFiles(t, true, backups...)
}

func TestRotateBackupsDeletesNothingOnListingFailure(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	// 0300 blocks listing; 0400 lists names but blocks stat.
	for _, mode := range []os.FileMode{0o300, 0o400} {
		t.Run(mode.String(), func(t *testing.T) {
			d, _ := retentionDB(t)
			backups := fiveBackups(t, d)
			if err := os.Chmod(d.dataDir, mode); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(d.dataDir, 0o700) })
			err := d.RotateBackups(t.Context())
			if chmodErr := os.Chmod(d.dataDir, 0o700); chmodErr != nil {
				t.Fatal(chmodErr)
			}
			if err == nil {
				t.Error("listing failure was not reported")
			}
			wantFiles(t, true, backups...)
		})
	}
}

func TestRotateBackupsStopsWhenCancelledOrUnbacked(t *testing.T) {
	d, _ := retentionDB(t)
	backups := fiveBackups(t, d)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := d.RotateBackups(ctx); err == nil {
		t.Error("cancelled rotation reported success")
	}
	wantFiles(t, true, backups...)

	memory, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer memory.Close()
	if err := (&DB{db: memory}).RotateBackups(t.Context()); err != nil {
		t.Errorf("in-memory database: %v", err)
	}
}

// Shutdown joins the worker, so a rotation waiting for a pooled connection
// must stop with its context.
func TestRotateBackupsCancelsWhileWaitingForConnection(t *testing.T) {
	d, _ := retentionDB(t)
	for range d.read.Stats().MaxOpenConnections {
		conn, err := d.read.Conn(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
	}
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- d.RotateBackups(ctx) }()
	select {
	case err := <-done:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("rotation = %v, want deadline exceeded", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("rotation ignored cancellation")
	}
}
