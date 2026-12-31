package local

import (
	"context"
	"errors"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/git"
	"github.com/ocman/ocman/internal/hostsvc"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/state"
	"github.com/ocman/ocman/internal/state/statetest"
	"github.com/ocman/ocman/internal/worktreecleanup"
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
		ctx, release := store.WorktreeActivity(ctx, state.WorktreeScope{})
		return ctx, release, nil
	}
	deps.AdmitWorktreeRollback = func(ctx context.Context, _ string) (context.Context, func(), error) {
		return store.TryWorktreeMaintenance(ctx, state.WorktreeScope{})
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

// Launching from a checkout that automatic cleanup removed brings it back first:
// nothing about the project can be read from a missing directory.
func TestWorktreeLaunchRestoresACleanedProjectDirectory(t *testing.T) {
	repo, err := filepath.EvalSymlinks(initRepo(t))
	if err != nil {
		t.Fatal(err)
	}
	cleaned, err := git.CreateWorktree(t.Context(), git.CreateWorktreeRequest{RepoRoot: repo, Branch: "cleaned", NewBranch: true})
	if err != nil {
		t.Fatal(err)
	}
	worktrees, err := git.ListWorktrees(t.Context(), repo)
	if err != nil || len(worktrees) != 2 {
		t.Fatalf("worktrees = %+v, %v", worktrees, err)
	}
	if err := git.RemoveWorktree(t.Context(), repo, cleaned.Path, false); err != nil {
		t.Fatal(err)
	}
	store, err := state.Open(statetest.Path(t), worktreecleanup.Schema)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if _, err := store.SQL().ExecContext(t.Context(), `INSERT INTO worktree_cleanup_checkout (owner, path, project, branch, head)
		VALUES (?, ?, ?, 'cleaned', ?)`, state.LocalRemoteID, cleaned.Path, repo, worktrees[1].Head); err != nil {
		t.Fatal(err)
	}
	var router *hostsvc.Router
	m := worktreecleanup.New(worktreecleanup.Deps{Store: store, Router: func() *hostsvc.Router { return router },
		Entries: func() []platforms.RegistryEntry { return nil }})
	h := New(Deps{Runtime: &fakeRuntime{endpoint: "http://127.0.0.1:4242"},
		WorktreeLease: directoryLease(store), WorktreeActivity: m.BeginDirectory, AdmitWorktreeRollback: m.AdmitRollback,
		CreatePlatformSession: func(context.Context, string, platforms.CreateSessionRequest, []platforms.PermissionRule) (*platforms.CreateSessionResponse, error) {
			return &platforms.CreateSessionResponse{ID: "ses"}, nil
		}})
	router = hostsvc.NewRouter(h)
	res, err := h.CreateWorktreeSession(t.Context(), hostsvc.WorktreeSessionRequest{ProjectDir: cleaned.Path, Branch: "feature", NewBranch: true})
	if err != nil {
		t.Fatal(err)
	}
	if !isDir(cleaned.Path) || !isDir(res.WorktreePath) {
		t.Fatal("launch succeeded without its checkouts")
	}
}

func directoryLease(store *state.DB) func(context.Context, string) (context.Context, func()) {
	return func(ctx context.Context, dir string) (context.Context, func()) {
		return store.WorktreeActivity(ctx, state.DirectoryScope(state.LocalRemoteID, dir))
	}
}

// Git may hand a launch any checkout of its project that has the branch, so none
// of them may be removed until its session exists.
func TestWorktreeLaunchKeepsTheProjectsCheckouts(t *testing.T) {
	repo := initRepo(t)
	store, err := state.Open(statetest.Path(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	removable := func(path string) bool {
		ctx, cancel := context.WithTimeout(t.Context(), 30*time.Millisecond)
		defer cancel()
		_, release, err := store.TryWorktreeMaintenance(ctx, state.DirectoryScope(state.LocalRemoteID, path))
		if err == nil {
			release()
		}
		return err == nil
	}
	sibling := git.WorktreePathFor(repo, "sibling")
	h := New(Deps{Runtime: &fakeRuntime{endpoint: "http://127.0.0.1:4242"}, WorktreeLease: directoryLease(store),
		WorktreeActivity: func(ctx context.Context, dir string) (context.Context, func(), error) {
			ctx, release := directoryLease(store)(ctx, dir)
			return ctx, release, nil
		},
		AdmitWorktreeRollback: func(ctx context.Context, path string) (context.Context, func(), error) {
			return store.TryWorktreeMaintenance(ctx, state.DirectoryScope(state.LocalRemoteID, path))
		},
		CreatePlatformSession: func(_ context.Context, _ string, req platforms.CreateSessionRequest, _ []platforms.PermissionRule) (*platforms.CreateSessionResponse, error) {
			if removable(req.Directory) || removable(sibling) {
				t.Error("a checkout of the project could be removed during the launch")
			}
			if !removable(git.WorktreePathFor(filepath.Join(filepath.Dir(repo), "other"), "sibling")) {
				t.Error("the launch held back another project's cleanup")
			}
			return nil, errors.New("creation failed")
		}})
	if _, err := h.CreateWorktreeSession(t.Context(), hostsvc.WorktreeSessionRequest{ProjectDir: repo, Branch: "feature", NewBranch: true}); err == nil {
		t.Fatal("launch succeeded")
	}
	// Rolling back needs the launch's own leases gone.
	if isDir(git.WorktreePathFor(repo, "feature")) {
		t.Error("the failed launch left its checkout behind")
	}
	if !removable(sibling) {
		t.Error("the launch leaked a lease")
	}
}
