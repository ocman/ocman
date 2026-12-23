package statebackups

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/state"
)

// An existing install is cleaned up without a new migration.
func TestRunRemovesExistingOldBackups(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.db")
	db, err := state.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for i := range 5 {
		if err := db.BackupSessionReferences(t.Context()); err != nil {
			t.Fatalf("backup %d: %v", i, err)
		}
	}
	count := func() int {
		files, err := filepath.Glob(path + ".backup-*")
		if err != nil {
			t.Fatal(err)
		}
		return len(files)
	}

	m := New(db)
	if m.Name() == "" || m.delay < time.Minute || m.interval != 24*time.Hour {
		t.Fatalf("module = %q after %v every %v", m.Name(), m.delay, m.interval)
	}
	m.Routes(nil)
	cancelled, stop := context.WithCancel(t.Context())
	stop()
	m.Run(cancelled)
	if n := count(); n != 5 {
		t.Fatalf("cancelled worker left %d backups, want 5", n)
	}

	m.delay = 0
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { m.Run(ctx); close(done) }()
	for deadline := time.Now().Add(10 * time.Second); count() != 3; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("%d backups left, want 3", count())
		}
	}
	cancel()
	<-done
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
}

// A failed rotation is logged and leaves the worker running until shutdown.
func TestRunSurvivesFailureAndMissingStore(t *testing.T) {
	New(nil).Run(t.Context())

	db, err := state.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	m := New(db)
	m.delay = 0
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	m.Run(ctx)
	if ctx.Err() == nil {
		t.Fatal("worker stopped after a failed rotation")
	}
}
