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
	"github.com/ocman/ocman/internal/gitexec"
	"github.com/ocman/ocman/internal/hostsvc"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/testutil"
)

type guardedFixture struct {
	h          *Host
	repo, path string
	admitted   int
	released   int
	recorded   []hostsvc.WorktreeCheckpoint
}

func newGuardedFixture(t *testing.T) *guardedFixture {
	t.Helper()
	repo, err := filepath.EvalSymlinks(initRepo(t))
	if err != nil {
		t.Fatal(err)
	}
	created, err := git.CreateWorktree(t.Context(), git.CreateWorktreeRequest{RepoRoot: repo, Branch: "retained", NewBranch: true, BaseRef: "HEAD"})
	if err != nil {
		t.Fatal(err)
	}
	f := &guardedFixture{repo: repo, path: created.Path}
	f.h = New(Deps{
		AdmitWorktreeRemoval: func(ctx context.Context, _ hostsvc.WorktreeRemovalRequest) (context.Context, func(), error) {
			f.admitted++
			return ctx, func() { f.released++ }, nil
		},
		RecordWorktreeRemoval: func(_ context.Context, checkpoint hostsvc.WorktreeCheckpoint, remove func() error) error {
			f.recorded = append(f.recorded, checkpoint)
			return remove()
		},
	})
	return f
}

func (f *guardedFixture) git(t *testing.T, args ...string) string {
	t.Helper()
	args = append([]string{"-c", "user.name=t", "-c", "user.email=t@e"}, args...)
	out, err := gitexec.Command(t.Context(), args...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func (f *guardedFixture) remove(t *testing.T) *hostsvc.WorktreeRemoval {
	t.Helper()
	removal, err := f.h.RemoveGuardedWorktree(t.Context(), hostsvc.WorktreeRemovalRequest{Dir: f.repo, Path: f.path})
	if err != nil {
		t.Fatal(err)
	}
	if f.admitted != f.released {
		t.Fatalf("admitted %d leases, released %d", f.admitted, f.released)
	}
	return removal
}

func (f *guardedFixture) assertKept(t *testing.T, removal *hostsvc.WorktreeRemoval, guard string) {
	t.Helper()
	if removal.Removed || removal.Refusal == nil || removal.Refusal.Guard != guard {
		t.Fatalf("removal = %+v (%+v), want guard %s", removal, removal.Refusal, guard)
	}
	if _, err := os.Stat(f.path); err != nil {
		t.Fatalf("refused removal touched the checkout: %v", err)
	}
}

func TestGuardedRemovalKeepsBranchAndCommits(t *testing.T) {
	f := newGuardedFixture(t)
	f.git(t, "-C", f.path, "commit", "--allow-empty", "-m", "unpushed work")
	head := f.git(t, "-C", f.path, "rev-parse", "HEAD")
	removal := f.remove(t)
	if !removal.Removed || removal.Refusal != nil || removal.Branch != "retained" || removal.Head != head {
		t.Fatalf("removal = %+v", removal)
	}
	if _, err := os.Stat(f.path); !os.IsNotExist(err) {
		t.Fatalf("checkout still there: %v", err)
	}
	if got := f.git(t, "-C", f.repo, "rev-parse", "refs/heads/retained"); got != head {
		t.Fatalf("branch moved to %s", got)
	}
	want := hostsvc.WorktreeCheckpoint{Project: f.repo, Path: f.path, Branch: "retained", Head: head}
	if len(f.recorded) != 1 || f.recorded[0] != want {
		t.Fatalf("recorded %+v, want %+v", f.recorded, want)
	}
}

func TestGuardedRemovalRefusals(t *testing.T) {
	for _, tc := range []struct {
		name, guard string
		// leased means the refusal must come from a check under the lease.
		leased bool
		setup  func(*testing.T, *guardedFixture)
	}{
		{"dirty", git.GuardDirty, false, func(t *testing.T, f *guardedFixture) { writeWork(t, f.path) }},
		{"dirtied while waiting for the lease", git.GuardDirty, true, func(t *testing.T, f *guardedFixture) {
			admit := f.h.deps.AdmitWorktreeRemoval
			f.h.deps.AdmitWorktreeRemoval = func(ctx context.Context, req hostsvc.WorktreeRemovalRequest) (context.Context, func(), error) {
				writeWork(t, f.path)
				return admit(ctx, req)
			}
		}},
		{"dirtied after the checks", git.GuardDirty, true, func(t *testing.T, f *guardedFixture) {
			f.h.deps.RecordWorktreeRemoval = func(_ context.Context, _ hostsvc.WorktreeCheckpoint, remove func() error) error {
				writeWork(t, f.path)
				return remove()
			}
		}},
		{"session", git.GuardSessionBusy, false, func(_ *testing.T, f *guardedFixture) {
			f.h.deps.AdmitWorktreeRemoval = func(ctx context.Context, _ hostsvc.WorktreeRemovalRequest) (context.Context, func(), error) {
				return ctx, nil, &git.WorktreeRefusal{Guard: git.GuardSessionBusy, SessionID: "s1"}
			}
		}},
		{"terminal", git.GuardTerminal, true, func(_ *testing.T, f *guardedFixture) {
			f.h.deps.TermWindows = func(context.Context, string) ([]hostsvc.TermWindow, error) {
				return []hostsvc.TermWindow{{Name: "shell"}}, nil
			}
		}},
		{"terminals unreadable", git.GuardTerminal, true, func(_ *testing.T, f *guardedFixture) {
			f.h.deps.TmuxSessions = func(context.Context) ([]hostsvc.TmuxSession, error) { return nil, errors.New("tmux unavailable") }
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newGuardedFixture(t)
			tc.setup(t, f)
			f.assertKept(t, f.remove(t), tc.guard)
			if (f.admitted == 1) != tc.leased || len(f.recorded) != 0 {
				t.Fatalf("admitted %d, recorded %v", f.admitted, f.recorded)
			}
		})
	}
}

func writeWork(t *testing.T, path string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(path, "notes"), []byte("valuable"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestGuardedRemovalFailsClosed(t *testing.T) {
	req := func(f *guardedFixture) hostsvc.WorktreeRemovalRequest {
		return hostsvc.WorktreeRemovalRequest{Dir: f.repo, Path: f.path}
	}
	f := newGuardedFixture(t)
	if _, err := New(Deps{}).RemoveGuardedWorktree(t.Context(), req(f)); !errors.Is(err, platforms.ErrUnsupported) {
		t.Fatalf("removal without guards = %v", err)
	}
	if _, err := f.h.RemoveGuardedWorktree(t.Context(), hostsvc.WorktreeRemovalRequest{Dir: t.TempDir(), Path: f.path}); !errors.Is(err, git.ErrNotARepo) {
		t.Fatalf("removal outside a repository = %v", err)
	}
	f.h.deps.RecordWorktreeRemoval = func(context.Context, hostsvc.WorktreeCheckpoint, func() error) error {
		return errors.New("receipt unavailable")
	}
	if _, err := f.h.RemoveGuardedWorktree(t.Context(), req(f)); err == nil || f.admitted != f.released {
		t.Fatalf("removal without a receipt = %v, leases %d/%d", err, f.admitted, f.released)
	}
	ctx, cancel := context.WithCancel(t.Context())
	f.h.deps.AdmitWorktreeRemoval = func(ctx context.Context, _ hostsvc.WorktreeRemovalRequest) (context.Context, func(), error) {
		cancel()
		return ctx, func() {}, nil
	}
	if _, err := f.h.RemoveGuardedWorktree(ctx, req(f)); err == nil {
		t.Fatal("removed for a caller that had gone away")
	}
	if _, err := os.Stat(f.path); err != nil {
		t.Fatal(err)
	}
}

// Once deletion starts, a caller that goes away must not leave half a checkout.
func TestGuardedRemovalOutlivesItsCaller(t *testing.T) {
	f := newGuardedFixture(t)
	ctx, cancel := context.WithCancel(t.Context())
	f.h.deps.RecordWorktreeRemoval = func(_ context.Context, _ hostsvc.WorktreeCheckpoint, remove func() error) error {
		cancel()
		return remove()
	}
	removal, err := f.h.RemoveGuardedWorktree(ctx, hostsvc.WorktreeRemovalRequest{Dir: f.repo, Path: f.path})
	if err != nil || !removal.Removed {
		t.Fatalf("removal = %+v, %v", removal, err)
	}
}

func TestGuardedRemovalReportsATimeout(t *testing.T) {
	// A large node_modules takes longer to delete than automatic cleanup allows.
	if guardedRemovalTimeout < time.Minute {
		t.Errorf("a requested removal is stopped after %s", guardedRemovalTimeout)
	}
	f := newGuardedFixture(t)
	limit := guardedRemovalTimeout
	guardedRemovalTimeout = 200 * time.Millisecond
	t.Cleanup(func() { guardedRemovalTimeout = limit })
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
	_, err = f.h.RemoveGuardedWorktree(t.Context(), hostsvc.WorktreeRemovalRequest{Dir: f.repo, Path: f.path})
	if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "partly deleted") || f.released != 1 {
		t.Fatalf("slow removal = %v, released %d", err, f.released)
	}
}

func TestInspectWorktrees(t *testing.T) {
	f := newGuardedFixture(t)
	writeWork(t, f.path)
	outside := filepath.Join(t.TempDir(), "outside")
	f.git(t, "-C", f.repo, "worktree", "add", "--detach", outside)
	// Asking from inside a linked worktree answers for the whole project.
	entries, err := f.h.InspectWorktrees(t.Context(), f.path)
	if err != nil || len(entries) != 3 {
		t.Fatalf("entries = %+v, %v", entries, err)
	}
	main, managed, detached := entries[0], entries[1], entries[2]
	if !main.Main || main.Managed || main.State != git.StateClean || main.Path != f.repo {
		t.Errorf("main checkout = %+v", main)
	}
	if managed.Main || !managed.Managed || managed.State != git.StateDirty || managed.Branch != "retained" {
		t.Errorf("managed worktree = %+v", managed)
	}
	if detached.Managed || detached.Branch != "" || detached.State != git.StateClean {
		t.Errorf("unmanaged worktree = %+v", detached)
	}
	if _, err := f.h.InspectWorktrees(t.Context(), t.TempDir()); !errors.Is(err, git.ErrNotARepo) {
		t.Fatalf("not a repository = %v", err)
	}
}
