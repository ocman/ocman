package worktreecleanup

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/git"
	"github.com/ocman/ocman/internal/hostsvc"
	"github.com/ocman/ocman/internal/state"
)

// preflightHost refuses listed checkouts, both before and during a removal, and
// keeps reporting the others after one is removed.
type preflightHost struct {
	*cleanupHost
	refuse    map[string]error
	preflight []string
	attempted []string
	listed    int
}

func (h *preflightHost) ListWorktrees(ctx context.Context, project string) ([]git.Worktree, error) {
	h.listed++
	return h.cleanupHost.ListWorktrees(ctx, project)
}

func (h *preflightHost) PreflightCleanup(_ context.Context, checkpoint hostsvc.WorktreeCheckpoint) error {
	h.preflight = append(h.preflight, checkpoint.Path)
	return h.refuse[checkpoint.Path]
}

func (h *preflightHost) CleanupWorktree(_ context.Context, req hostsvc.CleanupWorktreeRequest) error {
	h.attempted = append(h.attempted, req.Path)
	if err := h.refuse[req.Path]; err != nil {
		return err
	}
	h.removed = append(h.removed, req)
	h.entries = slices.DeleteFunc(slices.Clone(h.entries), func(e git.Worktree) bool { return e.Path == req.Path })
	return nil
}

var errDirty = &git.WorktreeRefusal{Guard: git.GuardDirty, Reason: `worktree has uncommitted changes: "x" is modified or untracked`}

// withCheckouts gives the fixture n eligible checkouts whose activity is already
// recorded, the first dirty ones of which have uncommitted changes.
func (f *fixture) withCheckouts(t *testing.T, n, dirty int) *preflightHost {
	t.Helper()
	f.p.SessionList, f.h.entries = nil, nil
	h := &preflightHost{cleanupHost: f.h, refuse: map[string]error{}}
	for i, id := range f.addCheckouts(n) {
		f.archive(t, id, f.now.Add(-retention-time.Hour))
		if _, err := f.m.observe(t.Context(), state.Key{Platform: "fake", SessionID: id}, 100, 100); err != nil {
			t.Fatal(err)
		}
		if i < dirty {
			h.refuse["/projects/.worktrees/repo/"+id] = errDirty
		}
	}
	router := hostsvc.NewRouter(h)
	f.m.d.Router = func() *hostsvc.Router { return router }
	return h
}

func TestDirtyCheckoutsDoNotUseUpTheRemovalLimit(t *testing.T) {
	f := newFixture(t)
	h := f.withCheckouts(t, 3*maxRemovalAttempts, 2*maxRemovalAttempts)
	f.sweep(t, maxRemovalAttempts) // every clean checkout gets its turn
	if len(h.attempted) != maxRemovalAttempts {
		t.Fatalf("attempted %d removals, want only the %d clean checkouts", len(h.attempted), maxRemovalAttempts)
	}
	// A checkout that was dirty is removed in the first sweep after it was cleaned up.
	clear(h.refuse)
	f.sweep(t, 2*maxRemovalAttempts)
}

func TestDirtyCheckoutPausesNoWorkAndListsNoNativeSessions(t *testing.T) {
	f := newFixture(t)
	f.withCheckouts(t, 2, 2)
	f.p.SessionIdentitiesFn = func(context.Context) ([]db.Session, error) {
		t.Error("listed native sessions although nothing can be removed")
		return nil, nil
	}
	_, release := f.store.WorktreeActivity(t.Context(), state.WorktreeScope{})
	done := make(chan error, 1)
	go func() { done <- f.m.Sweep(t.Context()) }()
	select {
	case err := <-done:
		release()
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		release()
		<-done
		t.Fatal("keeping a dirty checkout needed the exclusive lease")
	}
}

// Listing a project starts Git, or asks another machine, so it waits until the
// archive state leaves something to remove.
func TestSweepListsNoWorktreesForProjectsInUse(t *testing.T) {
	for _, tc := range []struct {
		name string
		prep func(*fixture, string)
		want int
	}{
		{"not archived", func(f *fixture, id string) { _ = f.store.UnarchiveSession(t.Context(), "fake", id) }, 0},
		{"archived recently", func(f *fixture, id string) { f.archive(t, id, f.now.Add(-time.Hour)) }, 0},
		{"archived long ago", func(*fixture, string) {}, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			h := f.withCheckouts(t, 1, 0)
			h.entries = nil
			tc.prep(f, "extra-0")
			f.sweep(t, 0)
			if h.listed != tc.want {
				t.Fatalf("listed worktrees %d times, want %d", h.listed, tc.want)
			}
		})
	}
}

// The early check only rules checkouts out. It never replaces the one under the lease.
func TestPreflightNeverAuthorizesRemoval(t *testing.T) {
	f := newFixture(t)
	h := f.withCheckouts(t, 1, 0)
	path := h.entries[0].Path
	late := &lateDirtyHost{h}
	router := hostsvc.NewRouter(late)
	f.m.d.Router = func() *hostsvc.Router { return router }
	f.sweep(t, 0)
	if !slices.Equal(h.preflight, []string{path}) || !slices.Equal(h.attempted, []string{path}) {
		t.Fatalf("preflight %v, attempted %v", h.preflight, h.attempted)
	}
}

// lateDirtyHost sees an edit arrive between the early check and the removal.
type lateDirtyHost struct{ *preflightHost }

func (h *lateDirtyHost) PreflightCleanup(ctx context.Context, c hostsvc.WorktreeCheckpoint) error {
	err := h.preflightHost.PreflightCleanup(ctx, c)
	h.refuse[c.Path] = errDirty
	return err
}

func TestPreflightReasonCodes(t *testing.T) {
	for _, tc := range []struct {
		name string
		prep func(*preflightHost)
		want string
	}{
		{"dirty", func(h *preflightHost) { h.refuse[h.entries[0].Path] = errDirty }, "uncommitted_changes"},
		{"terminal", func(h *preflightHost) { h.refuse[h.entries[0].Path] = errors.New("worktree has a tmux session") }, "owner_check_failed"},
		{"locked", func(h *preflightHost) { h.entries[0].Locked = true }, "unsafe_worktree_identity"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			h := f.withCheckouts(t, 1, 0)
			tc.prep(h)
			hook := cleanupLogHook(t)
			f.sweep(t, 0)
			reasons := cleanupLogEntry(t, hook, "worktree cleanup sweep").Data["retained_by_reason"].(map[string]int64)
			if len(reasons) != 1 || reasons[tc.want] != 1 || len(h.attempted) != 0 {
				t.Fatalf("retained %v after %d attempts, want %s without an attempt", reasons, len(h.attempted), tc.want)
			}
		})
	}
}
