package local

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/git"
	"github.com/ocman/ocman/internal/hostsvc"
	"github.com/ocman/ocman/internal/platforms"
)

func hasBranch(repo, branch string) bool {
	return exec.Command("git", "-C", repo, "show-ref", "--verify", "--quiet", "refs/heads/"+branch).Run() == nil
}

func isDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

// A definite failure removes what the attempt created and nothing else.
func TestWorktreeRollbackRemovesOnlyWhatTheAttemptCreated(t *testing.T) {
	rejected := errors.New("creation failed")
	pending := &platforms.CreationPendingError{SessionID: "ocm_owned", Err: rejected}
	for _, tc := range []struct {
		name                 string
		existing, checkedOut bool
		newBranch            bool
		cause                error
		wantBranch, wantTree bool
	}{
		{name: "new branch", newBranch: true, cause: rejected},
		{name: "existing branch", existing: true, newBranch: true, cause: rejected, wantBranch: true},
		{name: "attached branch", existing: true, cause: rejected, wantBranch: true},
		{name: "reused checkout", existing: true, checkedOut: true, newBranch: true, cause: rejected, wantBranch: true, wantTree: true},
		{name: "uncertain creation", newBranch: true, cause: pending, wantBranch: true, wantTree: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := initRepo(t)
			target := git.WorktreePathFor(repo, "feature")
			if tc.existing {
				args := []string{"-C", repo, "branch", "feature"}
				if tc.checkedOut {
					args = []string{"-C", repo, "worktree", "add", "-b", "feature", target}
				}
				if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
					t.Fatalf("%v: %s", err, out)
				}
			}
			h := New(Deps{Runtime: &fakeRuntime{endpoint: "http://127.0.0.1:4242"},
				CreatePlatformSession: func(_ context.Context, _ string, req platforms.CreateSessionRequest, _ []platforms.PermissionRule) (*platforms.CreateSessionResponse, error) {
					if !isDir(req.Directory) {
						t.Errorf("session created before its checkout %s", req.Directory)
					}
					return nil, tc.cause
				}})
			_, err := h.CreateWorktreeSession(t.Context(), hostsvc.WorktreeSessionRequest{ProjectDir: repo, Branch: "feature", NewBranch: tc.newBranch})
			if !errors.Is(err, rejected) {
				t.Fatalf("creation error = %v", err)
			}
			if got := hasBranch(repo, "feature"); got != tc.wantBranch {
				t.Errorf("branch kept = %v, want %v", got, tc.wantBranch)
			}
			if got := isDir(target); got != tc.wantTree {
				t.Errorf("checkout kept = %v, want %v", got, tc.wantTree)
			}
		})
	}
}

// A run that asks for the same branch waits, so a failing launch cannot remove
// a checkout another session has just started to use.
func TestWorktreeRollbackDoesNotRemoveAConcurrentRunsCheckout(t *testing.T) {
	repo := initRepo(t)
	launching, fail := make(chan struct{}), make(chan struct{})
	h := New(Deps{Runtime: &fakeRuntime{endpoint: "http://127.0.0.1:4242"},
		CreatePlatformSession: func(_ context.Context, _ string, req platforms.CreateSessionRequest, _ []platforms.PermissionRule) (*platforms.CreateSessionResponse, error) {
			if req.Title == "first" {
				close(launching)
				<-fail
				return nil, errors.New("creation failed")
			}
			return &platforms.CreateSessionResponse{ID: "ses_second"}, nil
		}})
	create := func(ctx context.Context, title string) error {
		_, err := h.CreateWorktreeSession(ctx, hostsvc.WorktreeSessionRequest{ProjectDir: repo, Branch: "feature", NewBranch: true, Title: title})
		return err
	}
	first, second := make(chan error, 1), make(chan error, 1)
	go func() { first <- create(t.Context(), "first") }()
	<-launching

	// A waiting caller can still give up.
	impatient, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	if err := create(impatient, "impatient"); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("waiting caller: %v", err)
	}
	go func() { second <- create(t.Context(), "second") }()
	select {
	case err := <-second:
		t.Errorf("second run did not wait for the first: %v", err)
		second <- err
	case <-time.After(200 * time.Millisecond):
	}
	close(fail)
	if err := <-first; err == nil {
		t.Fatal("first run succeeded")
	}
	if err := <-second; err != nil {
		t.Fatal(err)
	}
	if !isDir(git.WorktreePathFor(repo, "feature")) || !hasBranch(repo, "feature") {
		t.Fatal("the second run lost its checkout")
	}
}

// A checkout is visible before its launch settles. Anything that started using
// it in the meantime keeps it.
func TestWorktreeRollbackKeepsAnAdoptedCheckout(t *testing.T) {
	gitIn := func(t *testing.T, dir string, args ...string) {
		t.Helper()
		args = append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@e"}, args...)
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	for _, tc := range []struct {
		name  string
		adopt func(t *testing.T, path string, deps *Deps)
	}{
		{"local changes", func(t *testing.T, path string, _ *Deps) {
			if err := os.WriteFile(filepath.Join(path, "notes"), []byte("work"), 0o600); err != nil {
				t.Fatal(err)
			}
		}},
		{"new commit", func(t *testing.T, path string, _ *Deps) { gitIn(t, path, "commit", "--allow-empty", "-m", "work") }},
		{"other branch", func(t *testing.T, path string, _ *Deps) { gitIn(t, path, "switch", "-c", "elsewhere") }},
		{"terminal pane", func(_ *testing.T, _ string, deps *Deps) {
			deps.CheckWorktreeTerminals = func(context.Context, string) error { return errors.New("terminal pane uses the worktree") }
		}},
		{"terminal window", func(_ *testing.T, _ string, deps *Deps) {
			deps.TermWindows = func(context.Context, string) ([]hostsvc.TermWindow, error) { return make([]hostsvc.TermWindow, 1), nil }
		}},
		{"tmux session", func(_ *testing.T, path string, deps *Deps) {
			deps.TmuxSessions = func(context.Context) ([]hostsvc.TmuxSession, error) {
				return []hostsvc.TmuxSession{{Path: filepath.Join(path, "sub")}}, nil
			}
		}},
		{"other session", func(_ *testing.T, _ string, deps *Deps) {
			deps.AdmitWorktreeRollback = func(ctx context.Context, _ string) (context.Context, func(), error) {
				return ctx, nil, errors.New("in use")
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := initRepo(t)
			var h *Host
			h = New(Deps{Runtime: &fakeRuntime{endpoint: "http://127.0.0.1:4242"},
				CreatePlatformSession: func(_ context.Context, _ string, req platforms.CreateSessionRequest, _ []platforms.PermissionRule) (*platforms.CreateSessionResponse, error) {
					tc.adopt(t, req.Directory, &h.deps)
					return nil, errors.New("creation failed")
				}})
			if _, err := h.CreateWorktreeSession(t.Context(), hostsvc.WorktreeSessionRequest{ProjectDir: repo, Branch: "feature", NewBranch: true}); err == nil {
				t.Fatal("creation succeeded")
			}
			if !isDir(git.WorktreePathFor(repo, "feature")) || !hasBranch(repo, "feature") {
				t.Fatal("rollback removed a checkout that was in use")
			}
		})
	}
}

// The rollback takes the exclusive side of the lease its own launch holds.
func TestWorktreeRollbackReleasesTheLaunchLeaseFirst(t *testing.T) {
	repo := initRepo(t)
	held, admitted := false, false
	h := New(Deps{Runtime: &fakeRuntime{endpoint: "http://127.0.0.1:4242"},
		WorktreeActivity: func(ctx context.Context, _ string) (context.Context, func(), error) {
			held = true
			return ctx, func() { held = false }, nil
		},
		AdmitWorktreeRollback: func(ctx context.Context, path string) (context.Context, func(), error) {
			admitted = !held && filepath.Base(path) == "feature"
			return ctx, func() {}, nil
		},
		CreatePlatformSession: func(context.Context, string, platforms.CreateSessionRequest, []platforms.PermissionRule) (*platforms.CreateSessionResponse, error) {
			return nil, errors.New("creation failed")
		}})
	if _, err := h.CreateWorktreeSession(t.Context(), hostsvc.WorktreeSessionRequest{ProjectDir: repo, Branch: "feature", NewBranch: true}); err == nil || !admitted {
		t.Fatalf("err = %v, admitted without the launch lease = %v", err, admitted)
	}
	if isDir(git.WorktreePathFor(repo, "feature")) || hasBranch(repo, "feature") {
		t.Fatal("failed launch left its checkout behind")
	}
}
