package local

import (
	"context"
	"errors"
	"os"
	"os/exec"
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
