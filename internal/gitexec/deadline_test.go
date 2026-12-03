package gitexec

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/testutil"
)

// fakeGit puts a shell script on PATH as `git` for this test.
func fakeGit(t *testing.T, script string) {
	dir := t.TempDir()
	testutil.WriteScript(t, filepath.Join(dir, "git"), script)
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// shortenDefaultDeadline lowers the default subprocess deadline so a wedged
// fixture does not have to outlive the real budget.
func shortenDefaultDeadline(t *testing.T, d time.Duration) {
	t.Cleanup(func() { defaultCommandTimeout = DefaultCommandTimeout })
	defaultCommandTimeout = d
}

// A caller without a deadline must still get a bounded subprocess: one
// wedged git (credential prompt, hung filesystem) may not hold a fork slot
// for longer than the default deadline.
func TestCommandWithoutCallerDeadlineGetsDefault(t *testing.T) {
	fakeGit(t, "#!/bin/sh\nexec sleep 10\n")
	shortenDefaultDeadline(t, time.Second)
	started := time.Now()
	_, err := Command(t.Context(), "status").Output()
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("got %v, want context deadline exceeded", err)
	}
	if elapsed := time.Since(started); elapsed > 8*time.Second {
		t.Fatalf("wedged git ran %v, want capped by the 1s default deadline", elapsed)
	}
}

// An explicit caller deadline longer than the default must not be shortened
// by it: legitimate long git work (fetch, clone, big worktree add) finishes.
func TestCommandHonorsLongerCallerDeadline(t *testing.T) {
	fakeGit(t, "#!/bin/sh\nsleep 2\n")
	shortenDefaultDeadline(t, 500*time.Millisecond)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	if _, err := Command(ctx, "status").Output(); err != nil {
		t.Fatalf("git: %v, want the 30s caller deadline to win over the 500ms default", err)
	}
}

// A wedged command that times out must release its fork slot for the next
// caller rather than leaking it.
func TestDefaultDeadlineReleasesSlot(t *testing.T) {
	fakeGit(t, "#!/bin/sh\nexec sleep 10\n")
	shortenDefaultDeadline(t, time.Second)
	err := Command(t.Context(), "status").Run()
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("got %v, want context deadline exceeded", err)
	}
	select {
	case processSlots <- struct{}{}:
		<-processSlots
	default:
		t.Fatal("timed-out command leaked its process slot")
	}
}
