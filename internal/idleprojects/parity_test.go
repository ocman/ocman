package idleprojects

import (
	"maps"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/state"
	"github.com/ocman/ocman/internal/state/statetest"
)

// TestParityWithLegacySweep runs the shipped pre-projection sweep and the
// projection-based rewrite side by side over the same fixture — a main-checkout
// root with an archived session, a busy session, a naming-helper subagent and a
// folded-worktree child, plus a second root with an unarchived session, a
// deleted-checkout member resolved through history, and an unrelated busy
// session — and asserts identical grace-timer state and identical culls at
// identical ticks.
func TestParityWithLegacySweep(t *testing.T) {
	store := statetest.Open(t)
	ctx := t.Context()
	if err := store.SetSetting(ctx, setting, "1"); err != nil {
		t.Fatal(err)
	}
	archive := func(id string, at int64) { must(t, store.ArchiveSession(ctx, "test", id, at)) }
	unarchive := func(id string) { must(t, store.UnarchiveSession(ctx, "test", id)) }
	p := &fakePlatform{sessions: []db.Session{
		{ID: "arch", Directory: "/src/app", TimeUpdated: 100, Status: db.StatusDone},
		{ID: "worktree", ParentID: "arch", Directory: "/src/.worktrees/app/feat", TimeUpdated: 90, Status: db.StatusDone},
		{ID: "busy", Directory: "/src/app", TimeUpdated: 100, Status: db.StatusBusy},
		{ID: "helper", Title: "(naming subagent)", Directory: "/src/app", TimeUpdated: 100, Status: db.StatusDone},
		{ID: "quiet", Directory: "/src/other", TimeUpdated: 100, Status: db.StatusDone},
		{ID: "gone", Directory: "/deleted/checkout", TimeUpdated: 80, Status: db.StatusDone},
		{ID: "foreign", Directory: "/elsewhere", TimeUpdated: 100, Status: db.StatusBusy},
	}}
	archive("arch", 100)
	archive("worktree", 90)
	archive("helper", 100)
	archive("gone", 80)
	// One runtime per managed root: the fake forgets all roots on a stop.
	newRuntime := func(root string) *fakeRuntime {
		return &fakeRuntime{roots: []string{root}, missing: map[string]bool{"/deleted/checkout": true}, historical: map[string]string{"gone": "/src/other"}}
	}
	platforms := [2]*fakePlatform{p, p}
	runtimes := [2][2]*fakeRuntime{{newRuntime("/src/app"), newRuntime("/src/other")}, {newRuntime("/src/app"), newRuntime("/src/other")}}
	targets := func(side int) func() []Target {
		return func() []Target {
			return []Target{{Platform: platforms[side], Runtime: runtimes[side][0]}, {Platform: platforms[side], Runtime: runtimes[side][1]}}
		}
	}
	m := New(Deps{Store: store, Targets: targets(0)})
	legacy := &legacyModule{store: store, targets: targets(1)}
	start := time.Now()
	// A running routine claim in the app root blocks both sides identically
	// until it finishes.
	must(t, store.CreateRoutine(ctx, state.Routine{ID: "r", Name: "parity", Platform: "test", Directory: "/src/app", RemoteID: "local", SessionMode: "new"}))
	_, _, err := store.ClaimRoutineRun(ctx, state.RoutineRun{ID: "run", RoutineID: "r", State: "running", OccurrenceAt: 1})
	must(t, err)

	ticks := []struct {
		at     time.Duration
		mutate func()
	}{
		{at: 0}, // /src/app blocked by the busy session and the running routine claim; /src/other by the unarchived one.
		{at: time.Minute, mutate: func() {
			setStatus(p, "busy", db.StatusDone)
			archive("busy", 100)
			finished, err := store.FinishRoutineRun(ctx, "run", "success", "", "", 1, 0, false, false)
			must(t, err)
			if !finished {
				t.Fatal("routine run not finished")
			}
		}}, // /src/app eligible: grace starts.
		{at: 2 * time.Minute, mutate: func() {
			must(t, store.EnqueueMessage(ctx, state.QueuedMessage{Platform: "test", SessionID: "arch", Text: "later"}))
		}}, // queued prompt: /src/app loses eligibility mid-grace.
		{at: 3 * time.Minute, mutate: func() {
			queued, err := store.ListQueuedMessages(ctx, "test", "arch")
			must(t, err)
			for _, message := range queued {
				_, err := store.DeleteQueuedMessage(ctx, message.ID)
				must(t, err)
			}
		}}, // queue drained: /src/app grace restarts and is due on the next tick.
		{at: 4 * time.Minute, mutate: func() {
			archive("quiet", 100)
			p.sessions = append(p.sessions, db.Session{ID: "pend", Title: "(waiting subagent)", ParentID: "quiet", Directory: "/src/other", TimeUpdated: 100, Status: db.StatusWaiting})
			archive("pend", 100)
		}}, // /src/app due: culled. /src/other archived but blocked by the new waiting subagent.
		{at: 5 * time.Minute, mutate: func() {
			setStatus(p, "pend", db.StatusDone)
		}}, // subagent settles: /src/other grace starts.
		{at: 6 * time.Minute}, // /src/other due: culled.
		{at: 7 * time.Minute, mutate: func() {
			unarchive("arch")
		}}, // an unarchive cannot resurrect a culled project.
		{at: 8 * time.Minute},
	}
	for _, tk := range ticks {
		if tk.mutate != nil {
			tk.mutate()
		}
		if err := legacy.sweep(ctx, start.Add(tk.at)); err != nil {
			t.Fatal(err)
		}
		if _, err := m.sweep(ctx, start.Add(tk.at)); err != nil {
			t.Fatal(err)
		}
		for side, r := range runtimes {
			other := runtimes[(side+1)%2]
			if r[0].stops != other[0].stops || r[1].stops != other[1].stops {
				t.Fatalf("at %v: stops diverged: new=%d,%d legacy=%d,%d", tk.at, r[0].stops, r[1].stops, other[0].stops, other[1].stops)
			}
			if len(r[0].roots) != len(other[0].roots) || len(r[1].roots) != len(other[1].roots) {
				t.Fatalf("at %v: managed roots diverged", tk.at)
			}
		}
		if !maps.EqualFunc(legacy.idle, m.idle, func(a, b observation) bool { return a == b }) {
			t.Fatalf("at %v: grace timers diverged:\nnew    %v\nlegacy %v", tk.at, m.idle, legacy.idle)
		}
	}
	if runtimes[0][0].stops != 1 || runtimes[0][1].stops != 1 {
		t.Fatalf("stops = %d/%d, want the fixture to cull each root exactly once", runtimes[0][0].stops, runtimes[0][1].stops)
	}
	if p.lists == 0 {
		t.Fatal("the legacy reference never listed the platform")
	}
}

func setStatus(p *fakePlatform, id string, status db.SessionStatus) {
	for i, s := range p.sessions {
		if s.ID == id {
			p.sessions[i].Status = status
			return
		}
	}
	panic("unknown session " + id)
}
