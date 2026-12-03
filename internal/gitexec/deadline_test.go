package gitexec

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/testutil"
)

// holdForkSlots reserves n shared fork slots for the test's duration. With
// the pool at capacity, a command that leaked its slot blocks the final
// requireFreeForkSlot probe and cannot hide the leak.
func holdForkSlots(t *testing.T, n int) {
	for range n {
		select {
		case processSlots <- struct{}{}:
		default:
			t.Fatalf("fork pool has fewer than %d free slots", n)
		}
	}
	t.Cleanup(func() {
		for range n {
			<-processSlots
		}
	})
}

// requireFreeForkSlot fails unless a slot is available within d, which with
// the pool held at capacity means the command released its own slot.
func requireFreeForkSlot(t *testing.T, d time.Duration) {
	select {
	case processSlots <- struct{}{}:
		<-processSlots
	case <-time.After(d):
		t.Fatal("command leaked its process slot")
	}
}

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

// shortenDefaultWaitDelay lowers the default output-drain wait so a surviving
// helper fixture does not have to outlive the real bound.
func shortenDefaultWaitDelay(t *testing.T, d time.Duration) {
	t.Cleanup(func() { defaultWaitDelay = DefaultWaitDelay })
	defaultWaitDelay = d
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
// caller rather than leaking it. The pool is held one slot short of full
// first, so a single leaked slot cannot slip past the check.
func TestDefaultDeadlineReleasesSlot(t *testing.T) {
	fakeGit(t, "#!/bin/sh\nexec sleep 10\n")
	shortenDefaultDeadline(t, time.Second)
	holdForkSlots(t, maxConcurrentProcesses-1)
	err := Command(t.Context(), "status").Run()
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("got %v, want context deadline exceeded", err)
	}
	requireFreeForkSlot(t, 5*time.Second)
}

// A killed git can leave a transport helper that inherited its captured
// pipes, which would block the output drain and pin the fork slot. The
// default wait delay bounds that drain: the command returns on time and the
// slot comes back while the helper is still alive.
func TestDefaultWaitDelayReturnsSlotWithSurvivingHelper(t *testing.T) {
	fakeGit(t, "#!/bin/sh\nsleep 8 &\nprintf ok\n")
	shortenDefaultWaitDelay(t, time.Second)
	holdForkSlots(t, maxConcurrentProcesses-1)
	started := time.Now()
	_, err := Command(t.Context(), "status").Output()
	if elapsed := time.Since(started); elapsed > 5*time.Second {
		t.Fatalf("Output waited %v for the helper's pipe, want the 1s default wait delay to cut it off", elapsed)
	}
	if err != nil && !errors.Is(err, exec.ErrWaitDelay) {
		t.Fatalf("got %v, want success or exec wait-delay evidence", err)
	}
	requireFreeForkSlot(t, 5*time.Second)
}
