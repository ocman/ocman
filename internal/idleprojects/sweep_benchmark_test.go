package idleprojects

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/state"
	"github.com/ocman/ocman/internal/state/statetest"
)

// stoppingRuntime forgets nothing and stops nothing: the cull callback is
// refused, so every pass re-runs full eligibility without the fixture
// draining its managed roots.
type stoppingRuntime struct {
	roots      []string
	membership map[string]string
}

func (r *stoppingRuntime) ProjectRoot(_ context.Context, directory string) (string, error) {
	if root, ok := r.membership[directory]; ok {
		return root, nil
	}
	return state.ProjectRootForDirectory(directory), nil
}

func (r *stoppingRuntime) HistoricalSessionRoots(context.Context) (map[string]string, error) { return nil, nil }
func (r *stoppingRuntime) ManagedIdleProjects(context.Context) ([]string, error)             { return r.roots, nil }
func (r *stoppingRuntime) CullIdleProject(context.Context, string, func(context.Context) (bool, error)) (bool, error) {
	return false, errors.New("instance busy")
}

// BenchmarkSweepPass measures one full sweep at 2k sessions spread over 300
// project roots with three fully archived managed roots: one held by a busy
// session, one eligible, and one kept back by a queued message. The legacy
// side keeps its full platform listing and per-session queue probes but fakes
// the listing; the real listing additionally parsed every transcript and
// shelled a git probe per distinct directory, so the legacy numbers here
// understate it.
func BenchmarkSweepPass(b *testing.B) {
	store := statetest.Open(b)
	ctx := b.Context()
	if err := store.SetSetting(ctx, setting, "10"); err != nil {
		b.Fatal(err)
	}
	var sessions []db.Session
	for i := range 300 {
		root := fmt.Sprintf("/src/p%03d", i)
		for j := range 7 {
			s := db.Session{ID: fmt.Sprintf("s%03d-%d", i, j), Directory: root, TimeUpdated: int64(1000 + j), Status: db.StatusDone}
			if j%2 == 0 || i < 3 { // Managed roots are fully archived; the rest churn.
				if err := store.ArchiveSession(ctx, "test", s.ID, s.TimeUpdated); err != nil {
					b.Fatal(err)
				}
			}
			sessions = append(sessions, s)
		}
	}
	sessions[0].Status = db.StatusBusy // The first managed root stays ineligible cheaply.
	managed := []string{"/src/p000", "/src/p001", "/src/p002"}
	if err := store.EnqueueMessage(ctx, state.QueuedMessage{Platform: "test", SessionID: "s002-0", Text: "queued"}); err != nil {
		b.Fatal(err)
	}
	platform := &fakePlatform{sessions: sessions}
	runtime := &stoppingRuntime{roots: managed, membership: map[string]string{}}
	targets := func() []Target { return []Target{{Platform: platform, Runtime: runtime}} }
	legacy := &legacyModule{store: store, targets: targets, idle: map[state.Key]observation{}}
	m := New(Deps{Store: store, Targets: targets})
	if _, err := m.sweep(ctx, time.Now()); err != nil { // Warm the probe cache.
		b.Fatal(err)
	}
	if err := legacy.sweep(ctx, time.Now()); err != nil { // Warm the same database pages.
		b.Fatal(err)
	}
	b.Run("legacy", func(b *testing.B) {
		for b.Loop() {
			if err := legacy.sweep(ctx, time.Now()); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("projection", func(b *testing.B) {
		for b.Loop() {
			if _, err := m.sweep(ctx, time.Now()); err != nil {
				b.Fatal(err)
			}
		}
	})
}
