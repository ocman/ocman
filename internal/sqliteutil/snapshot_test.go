package sqliteutil

import (
	"bufio"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const (
	helperEnv     = "OCMAN_SNAPSHOT_HELPER"
	helperPathEnv = "OCMAN_SNAPSHOT_DB"
)

// TestSnapshotHelper is not a test: other tests run it as a second process,
// because SQLite's locks behave differently within one process.
func TestSnapshotHelper(t *testing.T) {
	mode, path := os.Getenv(helperEnv), os.Getenv(helperPathEnv)
	if mode == "" {
		t.Skip("helper process")
	}
	db := openWAL(t, path)
	switch mode {
	case "write": // commits until stdin closes, reporting each commit
		stop := make(chan struct{})
		go func() { _, _ = io.Copy(io.Discard, os.Stdin); close(stop) }()
		for {
			select {
			case <-stop:
				return
			case <-time.After(5 * time.Millisecond): // leave gaps for the lock
			}
			insertPair(t, db)
			fmt.Println("committed")
		}
	case "try-write": // one write without waiting for locks
		if _, err := db.Exec(`PRAGMA busy_timeout=0`); err != nil {
			t.Fatal(err)
		}
		_, err := db.Exec(`INSERT INTO a DEFAULT VALUES`)
		fmt.Printf("result: %v\n", err)
	case "hang-in-copy": // killed by its parent in the middle of a snapshot
		cloneFile = func(_, dst string) error {
			if err := os.WriteFile(dst, []byte("partial"), 0o600); err != nil {
				return err
			}
			fmt.Println("copying")
			select {}
		}
		_ = snapshotTo(db, path+".backup.db")
	}
}

func helper(t *testing.T, mode, path string) *exec.Cmd {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	t.Cleanup(cancel)
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestSnapshotHelper$", "-test.v")
	cmd.Env = append(os.Environ(), helperEnv+"="+mode, helperPathEnv+"="+path)
	return cmd
}

func openWAL(t *testing.T, path string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=wal_autocheckpoint(0)")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	return db
}

// seeded returns an owner-only WAL database whose rows are only in the WAL.
func seeded(t *testing.T) (*sql.DB, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "source.db")
	if err := SecurePaths(path, "test"); err != nil {
		t.Fatal(err)
	}
	db := openWAL(t, path)
	if _, err := db.Exec(`CREATE TABLE a (id INTEGER PRIMARY KEY, x); CREATE TABLE b (id INTEGER PRIMARY KEY, x); PRAGMA user_version=7`); err != nil {
		t.Fatal(err)
	}
	insertPair(t, db)
	if info, err := os.Stat(path + "-wal"); err != nil || info.Size() == 0 {
		t.Fatalf("rows are not in the WAL: %v", err)
	}
	return db, path
}

// insertPair adds one row to each table in one transaction, so a torn copy
// shows different counts.
func insertPair(t *testing.T, db *sql.DB) {
	t.Helper()
	if _, err := db.Exec(`BEGIN IMMEDIATE; INSERT INTO a(x) VALUES (randomblob(3000)); INSERT INTO b(x) VALUES (randomblob(3000)); COMMIT`); err != nil {
		t.Fatal(err)
	}
}

func snapshotTo(db *sql.DB, dest string) error {
	return Snapshot(db, filepath.Dir(dest), "snap-*.tmp", nil, func(tmp string) error { return os.Rename(tmp, dest) })
}

// checkSnapshot verifies the published file and returns its number of pairs.
func checkSnapshot(t *testing.T, path string) int {
	t.Helper()
	assertFileMode(t, path, 0o600)
	db, err := sql.Open("sqlite", "file:"+path+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var status, mode string
	var version, a, b int
	if err := db.QueryRow(`PRAGMA integrity_check`).Scan(&status); err != nil || status != "ok" {
		t.Fatalf("integrity = %q, %v", status, err)
	}
	if err := db.QueryRow(`PRAGMA journal_mode`).Scan(&mode); err != nil || mode != "delete" {
		t.Fatalf("journal mode = %q, %v; want a single-file database", mode, err)
	}
	if err := db.QueryRow(`SELECT (SELECT count(*) FROM a), (SELECT count(*) FROM b), user_version FROM pragma_user_version`).Scan(&a, &b, &version); err != nil {
		t.Fatal(err)
	}
	if a != b || version != 7 {
		t.Fatalf("torn snapshot: a=%d b=%d version=%d", a, b, version)
	}
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		if _, err := os.Lstat(path + suffix); !os.IsNotExist(err) {
			t.Fatalf("snapshot has a %s sidecar (%v)", suffix, err)
		}
	}
	return a
}

func assertNoStaging(t *testing.T, path string) {
	t.Helper()
	if left, _ := filepath.Glob(filepath.Join(filepath.Dir(path), "snap-*")); len(left) != 0 {
		t.Fatalf("staging files left: %v", left)
	}
}

func replaceClone(t *testing.T, fn func(src, dst string) error) {
	t.Helper()
	original := cloneFile
	cloneFile = fn
	t.Cleanup(func() { cloneFile = original })
}

// copyAsClone stands in for a clone on filesystems without one. It copies in
// another process, so it drops no SQLite lock in this one.
func copyAsClone(src, dst string) error { return exec.Command("cp", src, dst).Run() }

// requireClone fails the test when the snapshot would fall back.
func requireClone(t *testing.T, db *sql.DB, dest string) {
	t.Helper()
	if err := Snapshot(db, filepath.Dir(dest), "snap-*.tmp", func(db *sql.DB, tmp string) error {
		return cloneDatabase(t.Context(), db, tmp)
	}, func(tmp string) error { return os.Rename(tmp, dest) }); err != nil {
		t.Fatalf("clone: %v", err)
	}
}

func TestSnapshotContainsRowsOnlyInWAL(t *testing.T) {
	for name, clone := range map[string]func(string, string) error{
		"clone":            copyAsClone,
		"filesystem clone": cloneFileOS,
		"no clone support": func(string, string) error { return errors.ErrUnsupported },
	} {
		t.Run(name, func(t *testing.T) {
			replaceClone(t, clone)
			db, path := seeded(t)
			dest := path + ".backup.db"
			if name == "clone" {
				requireClone(t, db, dest)
			} else if err := snapshotTo(db, dest); err != nil {
				t.Fatal(err)
			}
			if n := checkSnapshot(t, dest); n != 1 {
				t.Fatalf("snapshot has %d rows, want 1", n)
			}
			assertNoStaging(t, path)
			// The source stays usable, and later writes do not reach the copy.
			insertPair(t, db)
			if n := checkSnapshot(t, dest); n != 1 {
				t.Fatalf("snapshot changed to %d rows", n)
			}
		})
	}
}

// Rotation orders backups by modification time, and a clone inherits its
// source's. An old source must not make a new backup look old.
func TestFilesystemCloneIsDatedNow(t *testing.T) {
	dir := t.TempDir()
	src, dst := filepath.Join(dir, "src"), filepath.Join(dir, "dst")
	for path, content := range map[string]string{src: "data", dst: ""} {
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	old := time.Now().Add(-30 * 24 * time.Hour)
	if err := os.Chtimes(src, old, old); err != nil {
		t.Fatal(err)
	}
	if err := cloneFileOS(src, dst); err != nil {
		t.Skipf("no clone support here: %v", err)
	}
	info, err := os.Stat(dst)
	if err != nil || time.Since(info.ModTime()) > time.Hour {
		t.Fatalf("clone dated %v, %v", info.ModTime(), err)
	}
	assertFileMode(t, dst, 0o600)
	if got, err := os.ReadFile(dst); err != nil || string(got) != "data" {
		t.Fatalf("clone = %q, %v", got, err)
	}
}

func TestCloneFileOSFailureKeepsReservedFile(t *testing.T) {
	dir := t.TempDir()
	dst := filepath.Join(dir, "dst")
	if err := os.WriteFile(dst, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := cloneFileOS(filepath.Join(dir, "missing"), dst); err == nil {
		t.Fatal("cloned a missing file")
	}
	if info, err := os.Stat(dst); err != nil || info.Size() != 0 {
		t.Fatalf("reserved file = %v, %v", info, err)
	}
}

// Another process commits throughout. Every snapshot must hold whole
// transactions and everything committed before it started.
func TestSnapshotWithConcurrentWriterProcess(t *testing.T) {
	clone, clones := cloneFile, 0
	if !canClone(t) {
		clone = copyAsClone
	}
	replaceClone(t, func(src, dst string) error { clones++; return clone(src, dst) })
	db, path := seeded(t)
	cmd := helper(t, "write", path)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	waitLine(t, stdout, "committed")
	go func() { _, _ = io.Copy(io.Discard, stdout) }()
	for i := range 8 {
		var before int
		if err := db.QueryRow(`SELECT count(*) FROM a`).Scan(&before); err != nil {
			t.Fatal(err)
		}
		dest := fmt.Sprintf("%s.backup-%d.db", path, i)
		if err := snapshotTo(db, dest); err != nil {
			t.Fatal(err)
		}
		if n := checkSnapshot(t, dest); n < before {
			t.Fatalf("snapshot has %d rows, %d were committed before it", n, before)
		}
	}
	_ = stdin.Close()
	if err := cmd.Wait(); err != nil {
		t.Fatalf("writer: %v", err)
	}
	if clones == 0 {
		t.Fatal("no snapshot was cloned")
	}
}

func canClone(t *testing.T) bool {
	t.Helper()
	dir := t.TempDir()
	src, dst := filepath.Join(dir, "src"), filepath.Join(dir, "dst")
	for _, path := range []string{src, dst} {
		if err := os.WriteFile(path, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return cloneFileOS(src, dst) == nil
}

func waitLine(t *testing.T, r io.Reader, want string) {
	t.Helper()
	scanner := bufio.NewScanner(r)
	for scanner.Scan() {
		if strings.Contains(scanner.Text(), want) {
			return
		}
	}
	t.Fatalf("helper ended without %q: %v", want, scanner.Err())
}

func TestCloneLocksOutOtherProcesses(t *testing.T) {
	db, path := seeded(t)
	var during string
	replaceClone(t, func(src, dst string) error {
		out, err := helper(t, "try-write", path).CombinedOutput()
		during = string(out)
		return errors.Join(err, copyAsClone(src, dst))
	})
	requireClone(t, db, path+".backup.db")
	if !strings.Contains(during, "SQLITE_BUSY") {
		t.Fatalf("write during the clone was not refused: %s", during)
	}
	out, err := helper(t, "try-write", path).CombinedOutput()
	if err != nil || !strings.Contains(string(out), "result: <nil>") {
		t.Fatalf("write lock kept after the clone: %v %s", err, out)
	}
}

func TestCloneRefusesNonEmptyWAL(t *testing.T) {
	db, path := seeded(t)
	replaceClone(t, func(string, string) error {
		t.Error("cloned while the WAL held transactions")
		return nil
	})
	conn, err := db.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cloneLocked(t.Context(), conn, path, path+".tmp"); !errors.Is(err, errWALNotEmpty) {
		t.Fatalf("error = %v", err)
	}
	_ = conn.Close()
	insertPair(t, db) // the lock was released
}

func TestSnapshotFallsBackWhenReaderPinsWAL(t *testing.T) {
	db, path := seeded(t)
	reader := openWAL(t, path)
	tx, err := reader.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := tx.QueryRow(`SELECT count(*) FROM a`).Scan(new(int)); err != nil {
		t.Fatal(err)
	}
	insertPair(t, db)
	replaceClone(t, func(string, string) error {
		t.Error("cloned although the checkpoint was blocked")
		return nil
	})
	dest := path + ".backup.db"
	start := time.Now()
	if err := snapshotTo(db, dest); err != nil {
		t.Fatal(err)
	}
	// The connection waits up to 5 seconds for locks; the optional clone must not.
	if waited := time.Since(start); waited > 3*time.Second {
		t.Fatalf("fell back only after %s", waited)
	}
	var timeout int
	if err := db.QueryRow(`PRAGMA busy_timeout`).Scan(&timeout); err != nil || timeout != 5000 {
		t.Fatalf("busy timeout after the snapshot = %d, %v; want 5000", timeout, err)
	}
	if n := checkSnapshot(t, dest); n != 2 {
		t.Fatalf("snapshot has %d rows, want 2", n)
	}
}

// A commit can land between the checkpoint and the write lock. The clone then
// starts over, and gives up when that keeps happening.
func TestCloneRetriesAfterCommitBehindCheckpoint(t *testing.T) {
	for _, tc := range []struct {
		name            string
		commits, clones int
	}{
		{"once", 1, 1},
		{"every attempt", cloneAttempts, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, path := seeded(t)
			writer := openWAL(t, path)
			checkpoints, clones := 0, 0
			afterCheckpoint = func() {
				if checkpoints++; checkpoints <= tc.commits {
					insertPair(t, writer)
				}
			}
			t.Cleanup(func() { afterCheckpoint = func() {} })
			replaceClone(t, func(src, dst string) error { clones++; return copyAsClone(src, dst) })
			dest := path + ".backup.db"
			if err := snapshotTo(db, dest); err != nil {
				t.Fatal(err)
			}
			if want := min(tc.commits+1, cloneAttempts); checkpoints != want || clones != tc.clones {
				t.Fatalf("checkpoints = %d, clones = %d; want %d, %d", checkpoints, clones, want, tc.clones)
			}
			if n := checkSnapshot(t, dest); n != 1+tc.commits {
				t.Fatalf("snapshot has %d rows, want %d", n, 1+tc.commits)
			}
		})
	}
}

func TestSnapshotReplacesBadClone(t *testing.T) {
	for name, clone := range map[string]func(src, dst string) error{
		"interrupted": func(src, dst string) error {
			return errors.Join(copyAsClone(src, dst), os.Truncate(dst, 5000), errors.New("interrupted"))
		},
		"short": func(src, dst string) error {
			return errors.Join(copyAsClone(src, dst), os.Truncate(dst, 4096))
		},
		"not a database": func(src, dst string) error {
			info, err := os.Stat(src)
			return errors.Join(err, os.WriteFile(dst, make([]byte, info.Size()), 0o600))
		},
		"different database": func(src, dst string) error {
			if err := copyAsClone(src, dst); err != nil {
				return err
			}
			other, err := sql.Open("sqlite", dst)
			if err != nil {
				return err
			}
			_, err = other.Exec(`PRAGMA user_version=8`)
			return errors.Join(err, other.Close())
		},
		"missing": func(_, dst string) error {
			return errors.Join(os.Remove(dst), os.WriteFile(dst, nil, 0o600))
		},
	} {
		t.Run(name, func(t *testing.T) {
			db, path := seeded(t)
			replaceClone(t, clone)
			dest := path + ".backup.db"
			if err := snapshotTo(db, dest); err != nil {
				t.Fatal(err)
			}
			if n := checkSnapshot(t, dest); n != 1 {
				t.Fatalf("snapshot has %d rows", n)
			}
			assertNoStaging(t, path)
		})
	}
}

func TestSnapshotProcessKilledWhileCopying(t *testing.T) {
	db, path := seeded(t)
	cmd := helper(t, "hang-in-copy", path)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	waitLine(t, stdout, "copying")
	_ = cmd.Process.Kill()
	_ = cmd.Wait()
	dest := path + ".backup.db"
	if _, err := os.Lstat(dest); !os.IsNotExist(err) {
		t.Fatalf("interrupted copy was published: %v", err)
	}
	insertPair(t, db) // the dead process's lock is gone
	if err := snapshotTo(db, dest); err != nil {
		t.Fatal(err)
	}
	if n := checkSnapshot(t, dest); n != 2 {
		t.Fatalf("snapshot has %d rows, want 2", n)
	}
}

func TestCloneRollbackJournalDatabase(t *testing.T) {
	db, path := seeded(t)
	if _, err := db.Exec(`PRAGMA journal_mode=DELETE`); err != nil {
		t.Fatal(err)
	}
	replaceClone(t, copyAsClone)
	requireClone(t, db, path+".backup.db")
	if n := checkSnapshot(t, path+".backup.db"); n != 1 {
		t.Fatalf("snapshot has %d rows", n)
	}
}

func TestSnapshotFailsWhenNoCopyIsPossible(t *testing.T) {
	db, path := seeded(t)
	if _, err := db.Exec(`BEGIN`); err != nil { // refuses both methods
		t.Fatal(err)
	}
	dest := path + ".backup.db"
	if err := snapshotTo(db, dest); err == nil {
		t.Fatal("snapshot succeeded")
	}
	if _, err := os.Lstat(dest); !os.IsNotExist(err) {
		t.Fatalf("published %v", err)
	}
	assertNoStaging(t, path)
}

func TestSnapshotOfMemoryDatabase(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(`CREATE TABLE a (x)`); err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(t.TempDir(), "copy.db")
	if err := snapshotTo(db, dest); err != nil {
		t.Fatal(err)
	}
}
