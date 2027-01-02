package git

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ocman/ocman/internal/srvtiming"
)

// initLargeTestRepo has enough files for Git to consider a parallel checkout.
func initLargeTestRepo(t *testing.T) string {
	t.Helper()
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_SYSTEM", os.DevNull)
	repo := initTestRepo(t)
	for i := range 150 {
		if err := os.WriteFile(filepath.Join(repo, fmt.Sprintf("file-%d", i)), fmt.Appendf(nil, "content %d\n", i), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	gitRun(t, repo, "add", ".")
	gitRun(t, repo, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "-m", "files")
	return repo
}

// checkoutWorkersStarted runs fn and counts the checkout processes Git started.
func checkoutWorkersStarted(t *testing.T, fn func()) int {
	t.Helper()
	trace := filepath.Join(t.TempDir(), "trace")
	t.Setenv("GIT_TRACE2_EVENT", trace)
	fn()
	out, err := os.ReadFile(trace)
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for line := range strings.Lines(string(out)) {
		if strings.Contains(line, `"event":"child_start"`) && strings.Contains(line, "checkout--worker") {
			count++
		}
	}
	return count
}

func TestWorktreeCheckoutRunsInParallel(t *testing.T) {
	for _, tc := range []struct {
		name, configured string
		want             int
	}{
		{"default", "", worktreeCheckoutWorkers},
		{"configured by the user", "1", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := initLargeTestRepo(t)
			if tc.configured != "" {
				gitRun(t, repo, "config", "checkout.workers", tc.configured)
			}
			var created *CreateWorktreeResult
			got := checkoutWorkersStarted(t, func() {
				var err error
				created, err = CreateWorktree(t.Context(), CreateWorktreeRequest{RepoRoot: repo, Branch: "parallel", NewBranch: true})
				if err != nil {
					t.Fatal(err)
				}
			})
			if got != tc.want {
				t.Errorf("new worktree used %d checkout workers, want %d", got, tc.want)
			}
			if status := freshGitOut(t, created.Path, "status", "--porcelain"); status != "" {
				t.Errorf("checkout is not clean: %s", status)
			}

			head := freshGitOut(t, created.Path, "rev-parse", "HEAD")
			gitRun(t, repo, "worktree", "remove", created.Path)
			got = checkoutWorkersStarted(t, func() {
				if err := RestoreCleanupWorktree(t.Context(), repo, created.Path, "parallel", head); err != nil {
					t.Fatal(err)
				}
			})
			if got != tc.want {
				t.Errorf("restored worktree used %d checkout workers, want %d", got, tc.want)
			}
		})
	}
}

func TestCreateWorktreeRecordsPhases(t *testing.T) {
	repo := initTestRepo(t)
	timings := srvtiming.NewCollector()
	if _, err := CreateWorktree(srvtiming.WithCollector(t.Context(), timings), CreateWorktreeRequest{RepoRoot: repo, Branch: "timed", NewBranch: true}); err != nil {
		t.Fatal(err)
	}
	for _, phase := range []string{"worktree_base;dur=", "worktree_checkout;dur="} {
		if !strings.Contains(timings.Header(), phase) {
			t.Errorf("timings %q miss %s", timings.Header(), phase)
		}
	}
}
