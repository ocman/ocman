package local

import (
	"context"
	"errors"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/git"
	"github.com/ocman/ocman/internal/hostsvc"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/state"
	"github.com/ocman/ocman/internal/state/statetest"
)

// leaseHooks wires a host to the owner's real checkout lease.
func leaseHooks(t *testing.T, deps Deps) Deps {
	t.Helper()
	store, err := state.Open(statetest.Path(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	deps.WorktreeActivity = func(ctx context.Context, _ string) (context.Context, func(), error) {
		ctx, release := store.WorktreeActivity(ctx)
		return ctx, release, nil
	}
	deps.AdmitWorktreeRollback = func(ctx context.Context, _ string) (context.Context, func(), error) {
		return store.TryWorktreeMaintenance(ctx)
	}
	return deps
}

// waitForBlockedLaunch returns once a launch waits for another one's checkout.
func waitForBlockedLaunch(t *testing.T) {
	t.Helper()
	buf := make([]byte, 4<<20)
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		if strings.Contains(string(buf[:runtime.Stack(buf, true)]), ".(*Host).lockCheckout(") {
			return
		}
	}
	t.Fatal("the second launch never reached the checkout")
}

// A launch waiting for the same checkout must not hold the lease the failing
// one needs to clean up.
func TestWorktreeRollbackIsNotBlockedByAWaitingLaunch(t *testing.T) {
	repo := initRepo(t)
	launching, fail := make(chan struct{}), make(chan struct{})
	reused := make(chan bool, 1)
	h := New(leaseHooks(t, Deps{Runtime: &fakeRuntime{endpoint: "http://127.0.0.1:4242"},
		CreatePlatformSession: func(_ context.Context, _ string, req platforms.CreateSessionRequest, _ []platforms.PermissionRule) (*platforms.CreateSessionResponse, error) {
			if req.Title == "first" {
				close(launching)
				<-fail
				return nil, errors.New("creation failed")
			}
			return &platforms.CreateSessionResponse{ID: "ses_second"}, nil
		}}))
	create := func(title string) (*hostsvc.WorktreeSessionResult, error) {
		return h.CreateWorktreeSession(t.Context(), hostsvc.WorktreeSessionRequest{ProjectDir: repo, Branch: "feature", NewBranch: true, Title: title})
	}
	first, second := make(chan error, 1), make(chan error, 1)
	go func() { _, err := create("first"); first <- err }()
	<-launching
	go func() {
		res, err := create("second")
		if err == nil {
			reused <- res.Reused
		}
		second <- err
	}()
	waitForBlockedLaunch(t)
	close(fail)
	select {
	case err := <-first:
		if err == nil {
			t.Fatal("first launch succeeded")
		}
	case <-time.After(rollbackTimeout / 2):
		t.Error("the waiting launch blocks the rollback")
		<-first
	}
	if err := <-second; err != nil {
		t.Fatal(err)
	}
	if <-reused {
		t.Error("the second launch got the failed one's checkout")
	}
}

// The caller can give up after the checkout exists and before its runtime does.
func TestWorktreeRollbackAfterCancellation(t *testing.T) {
	repo := initRepo(t)
	created := make(chan struct{})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	ctx = hostsvc.WithProgress(ctx, func(step, status string) {
		if step == hostsvc.StepWorktree && status == hostsvc.StepDone {
			cancel()
			close(created)
		}
	})
	h := New(leaseHooks(t, Deps{Runtime: &fakeRuntime{launchEndpoint: func() string {
		<-created
		return "http://127.0.0.1:4242"
	}},
		CreatePlatformSession: func(ctx context.Context, _ string, _ platforms.CreateSessionRequest, _ []platforms.PermissionRule) (*platforms.CreateSessionResponse, error) {
			return nil, ctx.Err()
		}}))
	if _, err := h.CreateWorktreeSession(ctx, hostsvc.WorktreeSessionRequest{ProjectDir: repo, Branch: "feature", NewBranch: true}); !errors.Is(err, context.Canceled) {
		t.Fatalf("creation error = %v", err)
	}
	if isDir(git.WorktreePathFor(repo, "feature")) || hasBranch(repo, "feature") {
		t.Fatal("cancelled launch left its checkout behind")
	}
}
