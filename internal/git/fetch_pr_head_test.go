package git

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ocman/ocman/internal/gitexec"
)

func TestFetchPRHeadRejectsIncompleteRequest(t *testing.T) {
	for _, tc := range []struct {
		repo, remote string
		number       int
	}{
		{"", "origin", 1},
		{"/repo", "", 1},
		{"/repo", "origin", 0},
	} {
		if _, err := FetchPRHead(context.Background(), tc.repo, tc.remote, tc.number); err == nil {
			t.Fatalf("FetchPRHead(%q, %q, %d) succeeded", tc.repo, tc.remote, tc.number)
		}
	}
}

func TestFetchPRHeadCreatesAndUpdatesStableBranch(t *testing.T) {
	root := t.TempDir()
	remote, source, target := filepath.Join(root, "remote.git"), filepath.Join(root, "source"), filepath.Join(root, "target")
	runFetchGit(t, "", "init", "--bare", remote)
	runFetchGit(t, "", "init", source)
	runFetchGit(t, source, "config", "user.email", "test@example.com")
	runFetchGit(t, source, "config", "user.name", "Test")
	runFetchGit(t, "", "init", target)
	runFetchGit(t, target, "remote", "add", "origin", remote)

	var latest string
	for _, content := range []string{"first", "second"} {
		if err := os.WriteFile(filepath.Join(source, "file.txt"), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		runFetchGit(t, source, "add", "file.txt")
		runFetchGit(t, source, "commit", "-m", content)
		latest = runFetchGit(t, source, "rev-parse", "HEAD")
		runFetchGit(t, source, "push", "--force", remote, "HEAD:refs/pull/7/head")

		branch, err := FetchPRHead(context.Background(), target, "origin", 7)
		if err != nil {
			t.Fatal(err)
		}
		if got := runFetchGit(t, target, "rev-parse", "refs/heads/"+branch); got != latest || branch != "ocman/pr-7" {
			t.Fatalf("branch = %q at %q, want ocman/pr-7 at %q", branch, got, latest)
		}
	}
}

func runFetchGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	if dir != "" {
		args = append([]string{"-C", dir}, args...)
	}
	out, err := gitexec.Command(t.Context(), args...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v: %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func TestFetchPRHeadDoesNotExposeGitOutput(t *testing.T) {
	bin := t.TempDir()
	git := filepath.Join(bin, "git")
	if err := os.WriteFile(git, []byte("#!/bin/sh\necho credential-secret >&2\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	_, err := FetchPRHead(context.Background(), "/repo", "origin", 7)
	if err == nil || strings.Contains(err.Error(), "credential-secret") {
		t.Fatalf("error = %v, want sanitized failure", err)
	}
}

// ocman/pr-N is also where an agent commits, so refreshing it may only move a
// branch whose commits all came from the PR.
func TestFetchPRHeadKeepsLocalCommits(t *testing.T) {
	root := t.TempDir()
	remote, source, target := filepath.Join(root, "remote.git"), filepath.Join(root, "source"), filepath.Join(root, "target")
	runFetchGit(t, "", "init", "--bare", remote)
	runFetchGit(t, "", "init", source)
	runFetchGit(t, "", "init", target)
	runFetchGit(t, target, "remote", "add", "origin", remote)
	for _, dir := range []string{source, target} {
		runFetchGit(t, dir, "config", "user.email", "test@example.com")
		runFetchGit(t, dir, "config", "user.name", "Test")
	}
	push := func(message string, args ...string) string {
		t.Helper()
		runFetchGit(t, source, append([]string{"commit", "--allow-empty", "-m", message}, args...)...)
		runFetchGit(t, source, "push", "--force", remote, "HEAD:refs/pull/7/head")
		return runFetchGit(t, source, "rev-parse", "HEAD")
	}
	fetch := func() (string, error) {
		t.Helper()
		_, err := FetchPRHead(t.Context(), target, "origin", 7)
		return runFetchGit(t, target, "rev-parse", "refs/heads/ocman/pr-7"), err
	}
	push("first")
	if _, err := fetch(); err != nil {
		t.Fatal(err)
	}
	// The contributor rewrote the PR; nothing local is lost by following it.
	rewritten := push("rewritten", "--amend")
	if got, err := fetch(); err != nil || got != rewritten {
		t.Fatalf("rewritten PR = %s, %v; want %s", got, err, rewritten)
	}

	runFetchGit(t, target, "checkout", "ocman/pr-7")
	runFetchGit(t, target, "commit", "--allow-empty", "-m", "local work")
	local := runFetchGit(t, target, "rev-parse", "HEAD")
	runFetchGit(t, target, "checkout", "--detach")
	if got, err := fetch(); err != nil || got != local {
		t.Fatalf("branch ahead of an unchanged PR = %s, %v; want %s", got, err, local)
	}
	push("upstream moved")
	if got, err := fetch(); !errors.Is(err, ErrPRBranchDiverged) || got != local {
		t.Fatalf("diverged branch = %s, %v; want %s kept and ErrPRBranchDiverged", got, err, local)
	}
}
