package git

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ocman/ocman/internal/testutil"
)

func guardOf(err error) string {
	var refusal *WorktreeRefusal
	if errors.As(err, &refusal) {
		return refusal.Guard
	}
	return ""
}

func TestCheckRemovableWorktreeGuards(t *testing.T) {
	for _, tc := range []struct {
		name, guard string
		change      func(t *testing.T, repo, path string) string // the path to check, empty for the worktree
	}{
		{name: "clean"},
		{name: "disposable dependencies", change: func(t *testing.T, _, path string) string {
			writeCleanupFile(t, path, "node_modules/pkg/index.js")
			return ""
		}},
		{name: "unpushed commit on a branch", change: func(t *testing.T, _, path string) string {
			runGit(t, path, "commit", "--allow-empty", "-m", "unpushed")
			return ""
		}},
		{name: "detached at a branch commit", change: func(t *testing.T, _, path string) string {
			runGit(t, path, "checkout", "--detach")
			return ""
		}},
		{name: "detached at a remote-tracking commit", change: func(t *testing.T, _, path string) string {
			runGit(t, path, "checkout", "--detach")
			runGit(t, path, "commit", "--allow-empty", "-m", "published")
			runGit(t, path, "update-ref", "refs/remotes/origin/topic", "HEAD")
			return ""
		}},
		{name: "main checkout", guard: GuardMainCheckout, change: func(_ *testing.T, repo, _ string) string { return repo }},
		{name: "unknown path", guard: GuardNotWorktree, change: func(_ *testing.T, _, path string) string { return path + "-other" }},
		{name: "directory inside the worktree", guard: GuardNotWorktree, change: func(t *testing.T, _, path string) string {
			if err := os.Mkdir(filepath.Join(path, "sub"), 0o700); err != nil {
				t.Fatal(err)
			}
			return filepath.Join(path, "sub")
		}},
		{name: "unmanaged", guard: GuardUnmanaged, change: func(t *testing.T, repo, _ string) string {
			other := filepath.Join(filepath.Dir(repo), "elsewhere")
			runGit(t, repo, "worktree", "add", "-b", "elsewhere", other)
			return other
		}},
		{name: "missing directory", guard: GuardMissing, change: func(t *testing.T, _, path string) string {
			if err := os.Rename(path, path+"-moved"); err != nil {
				t.Fatal(err)
			}
			return ""
		}},
		{name: "locked", guard: GuardLocked, change: func(t *testing.T, repo, path string) string {
			runGit(t, repo, "worktree", "lock", path)
			return ""
		}},
		{name: "tracked edit", guard: GuardDirty, change: func(t *testing.T, _, path string) string {
			writeCleanupFile(t, path, "README.md")
			return ""
		}},
		{name: "untracked file", guard: GuardDirty, change: func(t *testing.T, _, path string) string {
			writeCleanupFile(t, path, "notes.txt")
			return ""
		}},
		{name: "untracked beside ignored", guard: GuardDirty, change: func(t *testing.T, _, path string) string {
			writeCleanupFile(t, path, ".env")
			writeCleanupFile(t, path, "notes.txt")
			return ""
		}},
		{name: "hidden edit", guard: GuardDirty, change: func(t *testing.T, _, path string) string {
			runGit(t, path, "update-index", "--assume-unchanged", "README.md")
			return ""
		}},
		{name: "ignored secret", guard: GuardIgnoredFiles, change: func(t *testing.T, _, path string) string {
			writeCleanupFile(t, path, ".env")
			return ""
		}},
		{name: "submodule", guard: GuardSubmodules, change: func(t *testing.T, _, path string) string {
			runGit(t, path, "update-index", "--add", "--cacheinfo", "160000,"+runGit(t, path, "rev-parse", "HEAD")+",submodule")
			return ""
		}},
		{name: "unfinished merge", guard: GuardGitOperation, change: func(t *testing.T, _, path string) string {
			if err := os.WriteFile(runGit(t, path, "rev-parse", "--path-format=absolute", "--git-path", "MERGE_HEAD"), nil, 0o600); err != nil {
				t.Fatal(err)
			}
			return ""
		}},
		{name: "detached commits", guard: GuardDetachedCommits, change: func(t *testing.T, _, path string) string {
			runGit(t, path, "checkout", "--detach")
			runGit(t, path, "commit", "--allow-empty", "-m", "only here")
			return ""
		}},
		{name: "detached commits beside a corrupt ref", guard: GuardDetachedCommits, change: func(t *testing.T, repo, path string) string {
			runGit(t, path, "checkout", "--detach")
			runGit(t, path, "commit", "--allow-empty", "-m", "only here")
			// Git warns about it on stderr and still succeeds.
			if err := os.WriteFile(filepath.Join(repo, ".git", "refs", "heads", "crashed"), nil, 0o600); err != nil {
				t.Fatal(err)
			}
			return ""
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			repo, path, _ := cleanupFixture(t)
			if tc.change != nil {
				if other := tc.change(t, repo, path); other != "" {
					path = other
				}
			}
			entry, err := CheckRemovableWorktree(t.Context(), repo, path)
			if guardOf(err) != tc.guard || (err == nil) != (tc.guard == "") {
				t.Fatalf("CheckRemovableWorktree = %v, want guard %q", err, tc.guard)
			}
			if tc.guard == "" && (entry.Path != path || entry.Head == "") {
				t.Fatalf("returned the wrong checkout: %+v", entry)
			}
		})
	}
}

// A process ocman does not track can commit while the checks run.
func TestCheckRemovableWorktreeNoticesANewCommit(t *testing.T) {
	repo, path, _ := cleanupFixture(t)
	runGit(t, path, "checkout", "--detach")
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	testutil.WriteScript(t, filepath.Join(bin, "git"), fmt.Sprintf(`#!/bin/sh
if [ "$3" = status ]; then %[1]q -C "$2" -c user.name=t -c user.email=t@e -c core.hooksPath=/dev/null commit -q --allow-empty -m late >/dev/null 2>&1 || exit 1; fi
exec %[1]q "$@"
`, realGit))
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	if _, err := CheckRemovableWorktree(t.Context(), repo, path); guardOf(err) != GuardGitOperation {
		t.Fatalf("commit made during the check = %v", err)
	}
}

func TestCheckRemovableWorktreeReportsGitFailures(t *testing.T) {
	repo, path, _ := cleanupFixture(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := CheckRemovableWorktree(ctx, repo, path); err == nil || guardOf(err) != "" {
		t.Fatalf("cancelled probe = %v, want a failure rather than a guard", err)
	}
	if err := checkHeadOnBranch(t.Context(), repo, strings.Repeat("1", 40)); err == nil || guardOf(err) != "" {
		t.Fatalf("unknown commit = %v, want a failure", err)
	}
	// Automatic cleanup matches on this error, whichever local files it found.
	writeCleanupFile(t, path, ".env")
	if _, err := CheckRemovableWorktree(t.Context(), repo, path); !errors.Is(err, ErrWorktreeDirty) || !strings.Contains(err.Error(), ".env") {
		t.Fatalf("ignored file refusal = %v", err)
	}
}

func TestCheckoutStates(t *testing.T) {
	repo, dirty, _ := cleanupFixture(t)
	entries := []Worktree{{Path: repo}, {Path: dirty}, {Path: filepath.Join(repo, "gone")}, {Path: repo, Bare: true}}
	writeCleanupFile(t, dirty, "notes.txt")
	for _, branch := range []string{"ignored", "third", "fourth"} {
		created, err := CreateWorktree(t.Context(), CreateWorktreeRequest{RepoRoot: repo, Branch: branch, NewBranch: true, BaseRef: "HEAD"})
		if err != nil {
			t.Fatal(err)
		}
		if branch == "ignored" {
			writeCleanupFile(t, created.Path, ".env")
		}
		entries = append(entries, Worktree{Path: created.Path})
	}
	want := []string{StateClean, StateDirty, StateUnknown, StateUnknown, StateIgnoredFiles, StateClean, StateClean}
	if got := CheckoutStates(t.Context(), entries); !slices.Equal(got, want) {
		t.Fatalf("states = %v, want %v", got, want)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if got := CheckoutStates(ctx, entries[:1]); got[0] != StateUnknown {
		t.Fatalf("cancelled state = %v", got)
	}
	if got := CheckoutStates(t.Context(), nil); len(got) != 0 {
		t.Fatalf("no checkouts = %v", got)
	}
}
