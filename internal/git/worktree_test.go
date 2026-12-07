package git

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/ocman/ocman/internal/gitexec"
)

// cleanGitEnv returns os.Environ() with git context variables stripped.
// Pre-commit hooks (and other git tooling) inject GIT_DIR, GIT_INDEX_FILE,
// GIT_WORK_TREE, etc. which would cause git commands in test subprocesses
// to operate on the wrong repository.
func cleanGitEnv() []string {
	return gitexec.CleanEnv()
}

// initTestRepo creates a fresh git repo in a temp directory with one
// commit on `main` and returns the absolute path. The returned dir is
// cleaned up by t.TempDir.
//
// The repo is nested one level inside the temp dir (as "repo/") so
// that the `.worktrees` directory produced by WorktreePathFor lands inside the
// test's own isolated temp root rather than the shared OS temp
// directory. Without this nesting, concurrent test packages that all
// use branch names like "feature/login" can collide on the same
// `.worktrees/001/feature-login` path.
func initTestRepo(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	// Nest the repo under "repo/" so .worktrees/ stays inside this test's
	// unique temp root and never collides with other concurrent tests.
	root := t.TempDir()
	dir := filepath.Join(root, "repo")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir repo: %v", err)
	}
	// Resolve symlinks (macOS /var → /private/var) so later string
	// comparisons against `git rev-parse --show-toplevel` match.
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		dir = real
	}

	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		// Quiet user.email/name prompts on CI. Strip git context
		// variables so hooks (e.g. pre-commit) don't redirect git
		// commands into the wrong repository.
		cmd.Env = append(cleanGitEnv(),
			"GIT_AUTHOR_NAME=test",
			"GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=test",
			"GIT_COMMITTER_EMAIL=test@example.com",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	runGit("init", "-b", "main")
	runGit("config", "user.email", "test@example.com")
	runGit("config", "user.name", "test")
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("hi\n"), 0o644); err != nil {
		t.Fatalf("write README: %v", err)
	}
	runGit("add", "README.md")
	runGit("commit", "-m", "initial")
	return dir
}
