//go:build darwin || linux

package sqliteutil

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

// TestLockProbeHelper is not a test: it reports, from a second process, who
// holds SQLite's shared lock on a database file.
func TestLockProbeHelper(t *testing.T) {
	path := os.Getenv("OCMAN_LOCK_PROBE")
	if path == "" {
		t.Skip("helper process")
	}
	file, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	// SQLite's SHARED_FIRST and SHARED_SIZE.
	lock := unix.Flock_t{Type: unix.F_WRLCK, Start: 0x40000002, Len: 510}
	if err := unix.FcntlFlock(file.Fd(), unix.F_GETLK, &lock); err != nil {
		t.Fatal(err)
	}
	fmt.Printf("held: %v\n", lock.Type != unix.F_UNLCK)
}

// Closing any descriptor of the database drops this process's POSIX locks on
// it. Another process could then take exclusive access to a file in use.
func TestSnapshotKeepsSQLiteLocks(t *testing.T) {
	db, path := seeded(t)
	if err := snapshotTo(db, path+".backup.db"); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestLockProbeHelper$", "-test.v")
	cmd.Env = append(os.Environ(), "OCMAN_LOCK_PROBE="+path)
	out, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(out), "held: true") {
		t.Fatalf("SQLite's lock was dropped: %v %s", err, out)
	}
}
