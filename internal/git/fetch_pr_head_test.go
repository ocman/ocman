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
// prFixture is a clone (target) and a contributor's checkout (source) of one
// PR: push rewrites the PR to source's next commit, fetch brings it over.
type prFixture struct {
	source, target, remote string
}

func newPRFixture(t *testing.T) prFixture {
	t.Helper()
	root := t.TempDir()
	f := prFixture{remote: filepath.Join(root, "remote.git"), source: filepath.Join(root, "source"), target: filepath.Join(root, "target")}
	runFetchGit(t, "", "init", "--bare", f.remote)
	runFetchGit(t, "", "init", f.source)
	runFetchGit(t, "", "init", f.target)
	runFetchGit(t, f.target, "remote", "add", "origin", f.remote)
	for _, dir := range []string{f.source, f.target} {
		runFetchGit(t, dir, "config", "user.email", "test@example.com")
		runFetchGit(t, dir, "config", "user.name", "Test")
	}
	return f
}

func (f prFixture) publish(t *testing.T) string {
	t.Helper()
	runFetchGit(t, f.source, "push", "--force", f.remote, "HEAD:refs/pull/7/head")
	return runFetchGit(t, f.source, "rev-parse", "HEAD")
}

func (f prFixture) push(t *testing.T, message string, args ...string) string {
	t.Helper()
	runFetchGit(t, f.source, append([]string{"commit", "--allow-empty", "-m", message}, args...)...)
	return f.publish(t)
}

func (f prFixture) fetch(t *testing.T) (string, error) {
	t.Helper()
	_, err := FetchPRHead(t.Context(), f.target, "origin", 7)
	return runFetchGit(t, f.target, "rev-parse", "refs/heads/ocman/pr-7"), err
}

func TestFetchPRHeadKeepsLocalCommits(t *testing.T) {
	f := newPRFixture(t)
	target := f.target
	push := func(message string, args ...string) string { t.Helper(); return f.push(t, message, args...) }
	fetch := func() (string, error) { t.Helper(); return f.fetch(t) }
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

// A contributor may drop commits: the branch follows, as nothing is local.
func TestFetchPRHeadFollowsDroppedCommits(t *testing.T) {
	f := newPRFixture(t)
	kept := f.push(t, "kept")
	f.push(t, "dropped")
	if _, err := f.fetch(t); err != nil {
		t.Fatal(err)
	}
	runFetchGit(t, f.source, "reset", "--hard", kept)
	f.publish(t)
	if got, err := f.fetch(t); err != nil || got != kept {
		t.Fatalf("branch = %s, %v; want %s without the dropped commit", got, err, kept)
	}
}

// Git refuses to move a checked-out branch. Once its worktree is gone the next
// launch must recover, not mistake the PR's old commits for local ones.
func TestFetchPRHeadRecoversAfterARefusedUpdate(t *testing.T) {
	f := newPRFixture(t)
	first := f.push(t, "first")
	if _, err := f.fetch(t); err != nil {
		t.Fatal(err)
	}
	runFetchGit(t, f.target, "checkout", "ocman/pr-7")
	rewritten := f.push(t, "rewritten", "--amend")
	if got, err := f.fetch(t); err == nil || errors.Is(err, ErrPRBranchDiverged) || got != first {
		t.Fatalf("checked-out branch = %s, %v; want %s and a refused update", got, err, first)
	}
	runFetchGit(t, f.target, "checkout", "--detach")
	if got, err := f.fetch(t); err != nil || got != rewritten {
		t.Fatalf("after the worktree is gone = %s, %v; want %s", got, err, rewritten)
	}
}

// A launch cut off between moving the branch and recording the PR head leaves
// the old record. The PR's own commits must still not count as local ones.
func TestFetchPRHeadRecoversFromAnInterruptedRecord(t *testing.T) {
	f := newPRFixture(t)
	first := f.push(t, "first")
	if _, err := f.fetch(t); err != nil {
		t.Fatal(err)
	}
	f.push(t, "second")
	if _, err := f.fetch(t); err != nil {
		t.Fatal(err)
	}
	runFetchGit(t, f.target, "update-ref", "refs/ocman/pr-7", first)
	rewritten := f.push(t, "rewritten", "--amend")
	if got, err := f.fetch(t); err != nil || got != rewritten {
		t.Fatalf("branch = %s, %v; want %s", got, err, rewritten)
	}
}

// A branch from before ocman recorded PR heads may hold a dropped PR commit or
// local work. It must be neither launched as current nor overwritten.
func TestFetchPRHeadRefusesAnUnrecordedBranchAheadOfThePR(t *testing.T) {
	f := newPRFixture(t)
	kept := f.push(t, "kept")
	dropped := f.push(t, "dropped")
	if _, err := f.fetch(t); err != nil {
		t.Fatal(err)
	}
	runFetchGit(t, f.target, "update-ref", "-d", "refs/ocman/pr-7")
	runFetchGit(t, f.target, "update-ref", "-d", "refs/ocman/incoming/pr-7")
	runFetchGit(t, f.source, "reset", "--hard", kept)
	f.publish(t)
	for range 2 {
		if got, err := f.fetch(t); !errors.Is(err, ErrPRBranchDiverged) || got != dropped {
			t.Fatalf("branch = %s, %v; want %s kept and refused", got, err, dropped)
		}
	}
}

// Two launches of one PR share its refs, also from different worktrees.
func TestFetchPRHeadSerializesLaunchesOfOnePR(t *testing.T) {
	f := newPRFixture(t)
	f.push(t, "first")
	if _, err := f.fetch(t); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(t.TempDir(), "worktree")
	runFetchGit(t, f.target, "worktree", "add", "--detach", other, "ocman/pr-7")
	for range 5 {
		f.push(t, "rewritten", "--amend")
		errs := make(chan error, 4)
		for i := range cap(errs) {
			go func() {
				_, err := FetchPRHead(t.Context(), []string{f.target, other}[i%2], "origin", 7)
				errs <- err
			}()
		}
		for range cap(errs) {
			if err := <-errs; err != nil {
				t.Fatal(err)
			}
		}
	}
}

// Local work on top of commits the PR has since dropped: launching it would
// bring them back with the next push. Rebased without them, it is fine again.
func TestFetchPRHeadRefusesLocalWorkOnDroppedCommits(t *testing.T) {
	f := newPRFixture(t)
	kept := f.push(t, "kept")
	dropped := f.push(t, "dropped")
	if _, err := f.fetch(t); err != nil {
		t.Fatal(err)
	}
	runFetchGit(t, f.target, "checkout", "ocman/pr-7")
	runFetchGit(t, f.target, "commit", "--allow-empty", "-m", "local work")
	local := runFetchGit(t, f.target, "rev-parse", "HEAD")
	runFetchGit(t, f.source, "reset", "--hard", kept)
	f.publish(t)
	for range 2 { // the refusal must not record the new head
		if got, err := f.fetch(t); !errors.Is(err, ErrPRBranchDiverged) || got != local {
			t.Fatalf("branch = %s, %v; want %s kept and refused", got, err, local)
		}
	}
	runFetchGit(t, f.target, "rebase", "--empty=keep", "--onto", kept, dropped)
	rebased := runFetchGit(t, f.target, "rev-parse", "HEAD")
	if got, err := f.fetch(t); err != nil || got != rebased {
		t.Fatalf("rebased branch = %s, %v; want %s", got, err, rebased)
	}
}
