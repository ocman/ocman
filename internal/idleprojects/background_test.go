package idleprojects

import (
	"testing"
	"time"

	"github.com/ocman/ocman/internal/state"
)

func TestScheduledRoutineDoesNotBlockButActiveRunDoes(t *testing.T) {
	m, _, _ := setup(t)
	routine := state.Routine{ID: "r", Platform: "test", Name: "future", Prompt: "work", Directory: "/repo", RemoteID: "local", Enabled: true, ScheduleKind: "once", NextDueAt: time.Now().Add(time.Hour).UnixMilli(), SessionMode: "new"}
	must(t, m.deps.Store.CreateRoutine(t.Context(), routine))
	_, _, idle, err := m.eligible(t.Context(), m.deps.Targets()[0], "/repo", false)
	if err != nil || !idle {
		t.Fatal("future routine kept project alive", err)
	}
	_, claimed, err := m.deps.Store.ClaimRoutineRun(t.Context(), state.RoutineRun{ID: "run", RoutineID: "r", Trigger: "schedule", State: "running", OccurrenceAt: 1})
	if err != nil || !claimed {
		t.Fatal(err)
	}
	_, _, idle, err = m.eligible(t.Context(), m.deps.Targets()[0], "/repo", false)
	if err != nil || idle {
		t.Fatal("active run was ignored", err)
	}
}

func TestCompletedRoutineSessionNeedsNoArchive(t *testing.T) {
	m, _, _ := setup(t)
	routine := state.Routine{ID: "r", Platform: "test", Name: "routine", Directory: "/repo", RemoteID: "local", SessionMode: "reuse"}
	must(t, m.deps.Store.CreateRoutine(t.Context(), routine))
	_, _, err := m.deps.Store.ClaimRoutineRun(t.Context(), state.RoutineRun{ID: "run", RoutineID: "r", State: "running", OccurrenceAt: 1})
	must(t, err)
	must(t, m.deps.Store.LinkRoutineRun(t.Context(), "run", "test", "s", 1, true))
	finished, err := m.deps.Store.FinishRoutineRun(t.Context(), "run", "success", "", "", 1, 0, false, false)
	if err != nil || !finished {
		t.Fatal("finish routine run", finished, err)
	}
	must(t, m.deps.Store.UnarchiveSession(t.Context(), "test", "s"))
	_, _, idle, err := m.eligible(t.Context(), m.deps.Targets()[0], "/repo", false)
	if err != nil || !idle {
		t.Fatal("completed routine session prevented culling", err)
	}
}

func TestRetainedFactoryClaimDoesNotChangeIdleGrace(t *testing.T) {
	m, _, runtime := setup(t)
	_, err := m.deps.Store.SQL().ExecContext(t.Context(), `INSERT INTO factory_attempt
		(id, epic_id, work_item_id, sequence, phase, frozen_policy_json, created_at, updated_at)
		VALUES ('attempt', 'epic', 'work', 1, 'prepared', '{"repository":"/repo"}', 1, 1)`)
	must(t, err)

	now := time.Now()
	sweep(t, m, now)
	sweep(t, m, now.Add(time.Minute-time.Millisecond))
	if runtime.stops != 0 {
		t.Fatal("culled before the idle grace period elapsed")
	}
	sweep(t, m, now.Add(time.Minute))
	if runtime.stops != 1 {
		t.Fatalf("runtime stops = %d, want 1", runtime.stops)
	}
}
