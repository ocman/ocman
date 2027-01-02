package local

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/git"
	"github.com/ocman/ocman/internal/hostsvc"
	"github.com/ocman/ocman/internal/testutil"
)

func TestAutomaticWorktreeCleanupAndRestore(t *testing.T) {
	repo := initRepo(t)
	var err error
	repo, err = filepath.EvalSymlinks(repo)
	if err != nil {
		t.Fatal(err)
	}
	created, err := git.CreateWorktree(t.Context(), git.CreateWorktreeRequest{RepoRoot: repo, Branch: "retained", NewBranch: true, BaseRef: "HEAD"})
	if err != nil {
		t.Fatal(err)
	}
	entries, err := git.ListWorktrees(t.Context(), repo)
	if err != nil {
		t.Fatal(err)
	}
	var head string
	for _, entry := range entries {
		if entry.Path == created.Path {
			head = entry.Head
		}
	}
	req := hostsvc.CleanupWorktreeRequest{WorktreeCheckpoint: hostsvc.WorktreeCheckpoint{Project: repo, Path: created.Path, Branch: "retained", Head: head}}
	admitted, released := 0, 0
	h := New(Deps{AdmitWorktreeCleanup: func(ctx context.Context, got hostsvc.CleanupWorktreeRequest) (context.Context, func(), error) {
		if got.Path != req.Path {
			t.Fatal("wrong checkpoint")
		}
		admitted++
		return ctx, func() { released++ }, nil
	}})
	for _, tc := range []struct {
		name    string
		windows []hostsvc.TermWindow
		tmux    []hostsvc.TmuxSession
		err     error
	}{
		{name: "terminal", windows: []hostsvc.TermWindow{{Name: "shell"}}},
		{name: "tmux descendant", tmux: []hostsvc.TmuxSession{{Name: "shell", Path: created.Path + "/nested"}}},
		{name: "terminal probe failed", err: errors.New("unavailable")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h.deps.TermWindows = func(context.Context, string) ([]hostsvc.TermWindow, error) { return tc.windows, tc.err }
			h.deps.TmuxSessions = func(context.Context) ([]hostsvc.TmuxSession, error) { return tc.tmux, nil }
			if err := h.CleanupWorktree(t.Context(), req); err == nil {
				t.Fatal("unsafe cleanup accepted")
			}
			if admitted != released {
				t.Fatal("lease leaked")
			}
		})
	}
	h.deps.TermWindows = nil
	h.deps.TmuxSessions = func(context.Context) ([]hostsvc.TmuxSession, error) { return nil, errors.New("cannot inspect tmux") }
	if err := h.CleanupWorktree(t.Context(), req); err == nil {
		t.Fatal("ignored tmux error")
	}
	h.deps.TmuxSessions = nil
	if err := os.WriteFile(filepath.Join(created.Path, "notes"), []byte("valuable"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := h.CleanupWorktree(t.Context(), req); err == nil {
		t.Fatal("discarded untracked work")
	}
	before := admitted
	var refusal *git.WorktreeRefusal
	if err := h.PreflightCleanup(t.Context(), req.WorktreeCheckpoint); !errors.As(err, &refusal) || refusal.Guard != git.GuardDirty {
		t.Fatalf("preflight of a checkout with untracked work: %v", err)
	}
	if err := os.Remove(filepath.Join(created.Path, "notes")); err != nil {
		t.Fatal(err)
	}
	if err := h.PreflightCleanup(t.Context(), req.WorktreeCheckpoint); err != nil || admitted != before {
		t.Fatalf("preflight of a clean checkout: %v, %d admissions", err, admitted-before)
	}
	if err := h.CleanupWorktree(t.Context(), req); err != nil {
		t.Fatal(err)
	}
	if admitted != released {
		t.Fatal("lease leaked on successful removal")
	}
	if _, err := os.Stat(created.Path); !os.IsNotExist(err) {
		t.Fatal("checkout not removed")
	}
	if err := h.RestoreWorktree(t.Context(), req.WorktreeCheckpoint); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(created.Path); err != nil {
		t.Fatal(err)
	}
}

// Session work everywhere waits while automatic cleanup removes a checkout, so
// a removal someone asked for may take longer than this one.
func TestAutomaticCleanupKeepsItsShortLimit(t *testing.T) {
	repo, err := filepath.EvalSymlinks(initRepo(t))
	if err != nil {
		t.Fatal(err)
	}
	created, err := git.CreateWorktree(t.Context(), git.CreateWorktreeRequest{RepoRoot: repo, Branch: "retained", NewBranch: true, BaseRef: "HEAD"})
	if err != nil {
		t.Fatal(err)
	}
	head, err := git.CheckoutHead(t.Context(), created.Path)
	if err != nil {
		t.Fatal(err)
	}
	if cleanupRemovalTimeout > 15*time.Second {
		t.Errorf("automatic removal may hold the lease for %s", cleanupRemovalTimeout)
	}
	limit := cleanupRemovalTimeout
	cleanupRemovalTimeout = 200 * time.Millisecond
	t.Cleanup(func() { cleanupRemovalTimeout = limit })
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	testutil.WriteScript(t, filepath.Join(bin, "git"), fmt.Sprintf(`#!/bin/sh
if [ "$3" = worktree ] && [ "$4" = remove ]; then exec sleep 20; fi
exec %q "$@"
`, realGit))
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	released := false
	h := New(Deps{AdmitWorktreeCleanup: func(ctx context.Context, _ hostsvc.CleanupWorktreeRequest) (context.Context, func(), error) {
		return ctx, func() { released = true }, nil
	}})
	started := time.Now()
	err = h.CleanupWorktree(t.Context(), hostsvc.CleanupWorktreeRequest{WorktreeCheckpoint: hostsvc.WorktreeCheckpoint{Project: repo, Path: created.Path, Branch: "retained", Head: strings.Fields(head)[0]}})
	if !errors.Is(err, context.DeadlineExceeded) || !released || time.Since(started) > 15*time.Second {
		t.Fatalf("slow cleanup after %s: %v, lease released %v", time.Since(started), err, released)
	}
}

func TestWorktreeMaintenanceFailsWithoutAdmission(t *testing.T) {
	h := New(Deps{})
	if err := h.CleanupWorktree(t.Context(), hostsvc.CleanupWorktreeRequest{}); err == nil {
		t.Fatal("cleanup without admission")
	}
	h.deps.AdmitWorktreeCleanup = func(ctx context.Context, _ hostsvc.CleanupWorktreeRequest) (context.Context, func(), error) {
		return ctx, nil, errors.New("active session")
	}
	if err := h.CleanupWorktree(t.Context(), hostsvc.CleanupWorktreeRequest{}); err == nil {
		t.Fatal("cleanup bypassed admission failure")
	}
	h.deps.WorktreeActivity = func(ctx context.Context, _ string) (context.Context, func(), error) {
		return ctx, nil, errors.New("cannot restore")
	}
	if _, err := h.TermCreateWindow(t.Context(), "/repo"); err == nil {
		t.Fatal("terminal create bypassed activity")
	}
	if err := h.TermKillWindow(t.Context(), "/repo", "window"); err == nil {
		t.Fatal("terminal close bypassed activity")
	}
	if err := h.TermAttach(t.Context(), hostsvc.TermAttachRequest{Dir: "/repo"}, nil); err == nil {
		t.Fatal("terminal attach bypassed activity")
	}
	if _, err := h.CreateWorktreeSession(t.Context(), hostsvc.WorktreeSessionRequest{ProjectDir: "/repo"}); err == nil {
		t.Fatal("worktree creation bypassed activity")
	}
}
