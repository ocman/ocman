package idleprojects

import (
	"context"
	"testing"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/state/statetest"
)

func TestTickKeepsBaseCadenceWhileGraceTimerRuns(t *testing.T) {
	m, _ := stretchModule(t)
	must(t, m.deps.Store.ArchiveSession(t.Context(), "test", "s", 100))
	p := m.deps.Targets()[0].Platform.(*fakePlatform)
	p.sessions = []db.Session{{ID: "s", Directory: "/repo", TimeUpdated: 100, Status: db.StatusDone}}
	ctx := context.Background()
	if got := m.tick(ctx, m.maxTick); got != m.interval {
		t.Fatalf("interval with candidates = %v, want base", got)
	}
	if got := m.tick(ctx, m.interval); got != m.interval {
		t.Fatalf("interval with a running grace timer = %v, want base", got)
	}
}

func TestTickStaysFastAfterUncertainPass(t *testing.T) {
	m, _ := stretchModule(t)
	p := m.deps.Targets()[0].Platform.(*fakePlatform)
	p.err = context.Canceled
	if got := m.tick(context.Background(), m.maxTick); got != m.interval {
		t.Fatalf("interval after an uncertain pass = %v, want base", got)
	}
}

func TestTickStretchesWhenNoCandidatesAndResetsOnWork(t *testing.T) {
	m, r := stretchModule(t)
	ctx := context.Background()
	if got := m.tick(ctx, m.interval); got != 2*m.interval {
		t.Fatalf("first empty interval = %v, want %v", got, 2*m.interval)
	}
	if got := m.tick(ctx, 2*m.interval); got != 4*m.interval {
		t.Fatalf("second empty interval = %v, want %v", got, 4*m.interval)
	}
	if got := m.tick(ctx, 4*m.interval); got != 8*m.interval {
		t.Fatalf("third empty interval = %v, want %v", got, 8*m.interval)
	}
	if got := m.tick(ctx, m.maxTick); got != m.maxTick {
		t.Fatalf("interval past the cap = %v, want %v", got, m.maxTick)
	}
	// A session under a managed root is a candidate: the cadence resets.
	must(t, m.deps.Store.ArchiveSession(t.Context(), "test", "s", 100))
	p := m.deps.Targets()[0].Platform.(*fakePlatform)
	p.sessions = []db.Session{{ID: "s", Directory: "/repo", TimeUpdated: 100, Status: db.StatusDone}}
	if got := m.tick(ctx, m.maxTick); got != m.interval {
		t.Fatalf("candidate interval = %v, want %v", got, m.interval)
	}
	if r.stops != 0 {
		t.Fatal("tick culled before the timeout")
	}
}

func stretchModule(t *testing.T, sessions ...db.Session) (*Module, *fakeRuntime) {
	t.Helper()
	s := statetest.Open(t)
	p := &fakePlatform{sessions: sessions}
	r := &fakeRuntime{roots: []string{"/repo"}}
	m := New(Deps{Store: s, Targets: func() []Target { return []Target{{Platform: p, Runtime: r}} }})
	if err := s.SetSetting(t.Context(), setting, "1"); err != nil {
		t.Fatal(err)
	}
	return m, r
}
