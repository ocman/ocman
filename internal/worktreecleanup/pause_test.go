package worktreecleanup

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/git"
	"github.com/ocman/ocman/internal/hostsvc"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/platforms/platformtest"
)

func (f *fixture) admitOnRemove() {
	f.h.beforeRemove = func(ctx context.Context, req hostsvc.CleanupWorktreeRequest) error {
		_, release, err := f.m.AdmitCleanup(ctx, req)
		if err == nil {
			release()
		}
		return err
	}
}

// leaseFree reports whether session work can proceed right now.
func leaseFree(t *testing.T, f *fixture) bool {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Millisecond)
	defer cancel()
	_, release, err := f.store.TryWorktreeMaintenance(ctx)
	if err != nil {
		return false
	}
	release()
	return true
}

func TestSweepListsNativeSessionsOnceWithoutPausingSessionWork(t *testing.T) {
	f := newFixture(t)
	for _, id := range f.addCheckouts(3) {
		f.archive(t, id, f.now.Add(-retention-1))
	}
	listed := &relistingHost{cleanupHost: f.h, entries: f.h.entries}
	router := hostsvc.NewRouter(listed)
	f.m.d.Router = func() *hostsvc.Router { return router }
	f.admitOnRemove()
	reads := 0
	f.p.SessionIdentitiesFn = func(context.Context) ([]db.Session, error) {
		reads++
		if !leaseFree(t, f) {
			t.Error("listed a platform's sessions while session work was paused")
		}
		return nil, nil
	}
	f.sweep(t, 4)
	if reads != 1 {
		t.Errorf("listed %d times, want once per sweep", reads)
	}
	// A hub's request has no sweep before it and refreshes an old list itself.
	f.now = f.now.Add(2 * nativeRefresh)
	if _, release, err := f.m.AdmitCleanup(t.Context(), cleanupRequest()); err != nil {
		t.Fatal(err)
	} else {
		release()
	}
	if reads != 2 {
		t.Errorf("admission used a list older than its limit: %d reads", reads)
	}
}

func TestOwnerCheckDoesNotReadOtherMachines(t *testing.T) {
	f := newFixture(t)
	remote := &platformtest.Fake{PlatformID: "fake", SessionsFn: func(context.Context, string, int64) ([]db.Session, error) {
		t.Error("read a remote machine's sessions for a local removal")
		return nil, nil
	}}
	f.m.d.Entries = func() []platforms.RegistryEntry {
		return []platforms.RegistryEntry{{Key: "fake", Platform: f.p}, {Key: "r-elsewhere:fake", Platform: remote}}
	}
	_, release, err := f.m.AdmitCleanup(t.Context(), cleanupRequest())
	if err != nil {
		t.Fatal(err)
	}
	release()
}

func TestSweepWaitsForPendingTasksAndRetriesSoon(t *testing.T) {
	f := newFixture(t)
	f.m.d.Idle = func(context.Context) error {
		if !leaseFree(t, f) {
			t.Error("checked for tasks while session work was paused")
		}
		return errors.New("pending")
	}
	f.h.beforeRemove = func(context.Context, hostsvc.CleanupWorktreeRequest) error {
		t.Error("attempted a removal while a task was pending")
		return nil
	}
	if next := f.m.scheduledSweep(t.Context()); next != deferredInterval {
		t.Errorf("busy machine is retried in %v", next)
	}
	f.h.beforeRemove, f.m.d.Idle = nil, nil
	if next := f.m.scheduledSweep(t.Context()); next != sweepInterval || len(f.h.removed) != 1 {
		t.Errorf("idle machine: next %v, removed %d", next, len(f.h.removed))
	}
	// Nothing left to remove, so a pending task is no reason to come back early.
	f.m.d.Idle = func(context.Context) error { return errors.New("pending") }
	if next := f.m.scheduledSweep(t.Context()); next != sweepInterval {
		t.Errorf("nothing to do: next %v", next)
	}
	f.m.d.Ready = func(string) bool { return false }
	if next := f.m.scheduledSweep(t.Context()); next != deferredInterval {
		t.Errorf("unfinished import is retried in %v", next)
	}
}

type countingHost struct {
	*cleanupHost
	list func(project string) ([]git.Worktree, error)
}

func (h *countingHost) ListWorktrees(_ context.Context, project string) ([]git.Worktree, error) {
	return h.list(project)
}

func TestSweepSkipsRemovedCheckoutsWithoutTheLease(t *testing.T) {
	f := newFixture(t)
	for _, id := range f.addCheckouts(5) {
		f.archive(t, id, f.now.Add(-retention-1))
	}
	lists := 0
	host := &countingHost{cleanupHost: f.h, list: func(string) ([]git.Worktree, error) {
		lists++
		if !leaseFree(t, f) {
			t.Error("took the lease for a checkout that is gone")
		}
		return nil, nil
	}}
	router := hostsvc.NewRouter(host)
	f.m.d.Router = func() *hostsvc.Router { return router }
	f.sweep(t, 0)
	if lists != 1 {
		t.Errorf("listed the project %d times, want 1", lists)
	}
}
