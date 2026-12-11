package git

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func initFlightRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	gitRun(t, dir, "init", "-b", "main")
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("init\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	gitRun(t, dir, "add", "README.md")
	gitRun(t, dir, "commit", "-m", "initial")
	return dir
}

func TestDiffCacheSingleflightCallerCancellationDoesNotCancelPeer(t *testing.T) {
	dir := initFlightRepo(t)
	diffCacheMu.Lock()
	delete(diffCacheStorage, dir)
	diffCacheMu.Unlock()

	started := make(chan struct{})
	release := make(chan struct{})
	calls := 0
	prev := runDiffFn
	runDiffFn = func(ctx context.Context, target string) (*Diff, error) {
		calls++
		close(started)
		// Respect ctx.Done() so the test fails if diffCache forwards caller 1's
		// context instead of detaching the shared flight.
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-release:
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return &Diff{Repo: target, Branch: "main", Files: []DiffFile{}}, nil
		}
	}
	t.Cleanup(func() { runDiffFn = prev })

	waiters := make(chan struct{}, 2)
	cache := diffCache{onWait: func() { waiters <- struct{}{} }}
	ctx1, cancel1 := context.WithCancel(t.Context())
	defer cancel1()

	err1Ch := make(chan error, 1)
	go func() {
		_, err := cache.get(ctx1, dir, false)
		err1Ch <- err
	}()
	// Wait until caller 1 is executing inside the singleflight and waiting.
	<-started
	<-waiters

	// Caller 2 joins the same in-flight computation; wait until it is registered.
	type res2 struct {
		diff *Diff
		err  error
	}
	res2Ch := make(chan res2, 1)
	go func() {
		d, err := cache.get(t.Context(), dir, false)
		res2Ch <- res2{diff: d, err: err}
	}()
	<-waiters

	// Cancel caller 1 while both callers share the blocked flight; caller 1
	// exits with context.Canceled without canceling the shared work or caller 2.
	cancel1()
	if err1 := <-err1Ch; !errors.Is(err1, context.Canceled) {
		t.Fatalf("caller 1 err = %v, want context.Canceled", err1)
	}

	close(release)
	r2 := <-res2Ch
	if r2.err != nil || r2.diff == nil || r2.diff.Repo != dir {
		t.Fatalf("caller 2 failed: diff=%v err=%v", r2.diff, r2.err)
	}
	if calls != 1 {
		t.Fatalf("runDiffFn calls = %d, want 1 shared flight", calls)
	}
}

func TestListBranchesDoesNotTruncateLeadingNonHeadBranch(t *testing.T) {
	dir := initFlightRepo(t)
	// Create a second branch with a newer commit, then switch back to main
	// so the newest-by-committerdate branch is NOT HEAD (would start with
	// a space in %(HEAD) %(refname:short)).
	gitRun(t, dir, "checkout", "-b", "feature/alpha")
	if err := os.WriteFile(filepath.Join(dir, "f.txt"), []byte("1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	gitRun(t, dir, "add", "f.txt")
	time.Sleep(1100 * time.Millisecond)
	gitRun(t, dir, "commit", "-m", "newer commit on feature")
	gitRun(t, dir, "checkout", "main")

	branches, err := ListBranches(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(branches) != 2 || branches[0] != "main" || branches[1] != "feature/alpha" {
		t.Fatalf("branches = %v, want [main feature/alpha]", branches)
	}
}
