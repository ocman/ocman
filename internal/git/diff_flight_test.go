package git

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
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
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("hello\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Clear any cached entry for dir.
	diffCacheMu.Lock()
	delete(diffCacheStorage, dir)
	diffCacheMu.Unlock()

	var cache diffCache
	ctxCanceled, cancel := context.WithCancel(t.Context())
	cancel()

	// Caller 1 starts a flight with an already-canceled context; caller 2
	// with a live context joins or runs and must succeed.
	var (
		wg      sync.WaitGroup
		err1    error
		diff2   *Diff
		err2    error
	)
	wg.Add(2)
	go func() {
		defer wg.Done()
		_, err1 = cache.get(ctxCanceled, dir, false)
	}()
	go func() {
		defer wg.Done()
		diff2, err2 = cache.get(t.Context(), dir, false)
	}()
	wg.Wait()

	if err1 != nil && !errors.Is(err1, context.Canceled) {
		t.Fatalf("caller 1 unexpected error: %v", err1)
	}
	if err2 != nil || diff2 == nil {
		t.Fatalf("caller 2 failed: diff=%v err=%v", diff2, err2)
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
