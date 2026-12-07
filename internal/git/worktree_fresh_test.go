package git

import (
	"path/filepath"
	"testing"

	"github.com/ocman/ocman/internal/gitexec"
)

func freshGitOut(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := gitexec.Output(t.Context(), dir, args...)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestWorktreeRemoteDefaultChanged(t *testing.T) {
	upstream := initTestRepo(t)
	repo := filepath.Join(t.TempDir(), "checkout")
	gitRun(t, upstream, "clone", upstream, repo)
	gitRun(t, upstream, "checkout", "-b", "trunk")
	gitRun(t, upstream, "commit", "--allow-empty", "-m", "new default")
	gitRun(t, repo, "config", "remote.origin.fetch", "+refs/heads/main:refs/remotes/origin/main")
	res, err := CreateWorktree(t.Context(), CreateWorktreeRequest{RepoRoot: repo, Branch: "fresh", NewBranch: true})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := freshGitOut(t, res.Path, "rev-parse", "HEAD"), freshGitOut(t, upstream, "rev-parse", "HEAD"); got != want {
		t.Fatalf("HEAD = %s, want new remote default %s", got, want)
	}
}

func TestWorktreeExplicitRemoteFailure(t *testing.T) {
	upstream := initTestRepo(t)
	repo := filepath.Join(t.TempDir(), "checkout")
	gitRun(t, upstream, "clone", upstream, repo)
	gitRun(t, repo, "remote", "set-url", "origin", filepath.Join(t.TempDir(), "missing"))
	base := "refs/remotes/origin/main"
	if got, err := freshWorktreeBase(t.Context(), repo, base); err != nil || got != base {
		t.Fatalf("cached explicit base = %q, %v", got, err)
	}
	if _, err := freshWorktreeBase(t.Context(), repo, "refs/remotes/missing/main"); err == nil {
		t.Fatal("missing explicit base must still fail")
	}
	// A local choice remains usable offline, including an existing branch that
	// the form originally requested as new.
	gitRun(t, repo, "branch", "existing")
	if _, err := CreateWorktree(t.Context(), CreateWorktreeRequest{RepoRoot: repo, Branch: "existing", NewBranch: true}); err != nil {
		t.Fatal(err)
	}
}

func TestWorktreeNonOriginRemote(t *testing.T) {
	upstream := initTestRepo(t)
	repo := filepath.Join(t.TempDir(), "checkout")
	gitRun(t, upstream, "clone", upstream, repo)
	gitRun(t, repo, "remote", "rename", "origin", "upstream")
	gitRun(t, upstream, "commit", "--allow-empty", "-m", "new commit")
	for _, base := range []string{"", "refs/remotes/upstream/main"} {
		got, err := freshWorktreeBase(t.Context(), repo, base)
		if want := freshGitOut(t, upstream, "rev-parse", "HEAD"); err != nil || got != want {
			t.Fatalf("base %q = %q, %v; want %s", base, got, err, want)
		}
	}
	gitRun(t, repo, "remote", "add", "other", upstream)
	if got, err := freshWorktreeBase(t.Context(), repo, ""); err != nil || got != "refs/heads/main" {
		t.Fatalf("ambiguous default fallback = %q, %v", got, err)
	}
}
