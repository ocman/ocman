package opencode

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/ocman/ocman/internal/db"
	ocapi "github.com/ocman/ocman/internal/platforms/opencode/api"
)

func newTestAdapter() *Adapter {
	turns := newLiveStatusRegistry()
	turns.disc = td
	return &Adapter{prompts: newLivePromptRegistry(), turns: turns, rt: td}
}

// Entries are per-port so one instance's snapshot can't erase another's.
func TestSeedSessionStatus_IsolatesPorts(t *testing.T) {
	a := newTestAdapter()
	ports := map[string]string{"/a": "7777", "/b": "8888"}
	a.SeedSessionStatus("7777", 0, 0, map[string]string{"s1": "busy"})
	a.SeedSessionStatus("8888", 0, 0, map[string]string{"s2": "busy"})
	a.SeedSessionStatus("8888", 0, 0, map[string]string{})

	if got := a.turns.turnState("s1", "/a", ports); got != db.TurnRunning {
		t.Errorf("port 7777's session = %v, want TurnRunning", got)
	}
	if got := a.turns.turnState("s2", "/b", ports); got != db.TurnSettled {
		t.Errorf("port 8888's session = %v, want TurnSettled", got)
	}
}

// A departing instance takes its knowledge with it: its sessions become
// unobservable, which is what settles an unfinished turn as interrupted.
func TestClearSessionStatusForPort(t *testing.T) {
	a := newTestAdapter()
	ports := map[string]string{"/work": "7777"}
	stale := a.StatusPortGeneration("7777")
	a.SeedSessionStatus("7777", stale, 0, map[string]string{"s1": "busy"})
	a.ClearSessionStatusForPort("7777")

	if got := a.turns.turnState("s1", "/work", ports); got != db.TurnUnobserved {
		t.Errorf("turnState after clear = %v, want TurnUnobserved", got)
	}
	// The generation bump must reject a late event from the dead stream.
	a.ObserveSessionStatus("7777", stale, "s1", "busy")
	if got := a.turns.turnState("s1", "/work", ports); got != db.TurnUnobserved {
		t.Errorf("stale-generation event was accepted: %v", got)
	}
}

func TestStatusPortGeneration_RejectsStaleSeed(t *testing.T) {
	a := newTestAdapter()
	ports := map[string]string{"/work": "7777"}
	generation := a.StatusPortGeneration("7777")
	a.ClearSessionStatusForPort("7777") // bumps the generation
	a.SeedSessionStatus("7777", generation, 0, map[string]string{"s1": "busy"})
	if got := a.turns.turnState("s1", "/work", ports); got != db.TurnUnobserved {
		t.Errorf("stale-generation seed was accepted: %v", got)
	}
}

func TestSettleStatus_NilRegistryLeavesInferenceAlone(t *testing.T) {
	var a *Adapter
	if got := a.settleStatus("s1", "/work", db.StatusBusy, nil); got != db.StatusBusy {
		t.Errorf("nil adapter settleStatus = %v, want the inference back", got)
	}
	bare := &Adapter{rt: td}
	if got := bare.settleStatus("s1", "/work", db.StatusBusy, nil); got != db.StatusBusy {
		t.Errorf("nil registry settleStatus = %v, want the inference back", got)
	}
}

// OpenCode scopes /session/status per directory, so the unscoped read on a
// project instance never lists its worktree sessions. Seeding from it alone
// marked the port seeded and settled a busy worktree session (e.g. a `!`
// shell still running) as done.
//
// A busy row in a deleted worktree must not be read: OpenCode would boot
// state for it, and its failed read would block the whole seed.
func TestSeedSessionStatusFromInstance_IncludesWorktreeDirectories(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "project")
	worktree := filepath.Join(base, ".worktrees", "project", "feature")
	deleted := filepath.Join(base, ".worktrees", "project", "deleted")
	if err := os.MkdirAll(worktree, 0o755); err != nil {
		t.Fatal(err)
	}
	ResetCaches()
	fake := newOpencodeFake(t)
	fake.turnStatus = map[string]string{}
	fake.turnStatusByDir = map[string]map[string]string{
		root:     {},
		worktree: {"ses-worktree": "busy"},
	}
	a := New(newTestDBWithSessions(t, []testSession{
		{id: "ses-root", directory: root},
		{id: "ses-worktree", directory: worktree, busy: true},
		{id: "ses-deleted", directory: deleted, busy: true},
	}), nil, nil, ocapi.Auth{})

	port := fake.Port()
	if !a.SeedSessionStatusFromInstance(context.Background(), port, 0, []string{root}) {
		t.Fatal("SeedSessionStatusFromInstance reported failure")
	}
	if got := a.turns.turnStateForPort("ses-worktree", port); got != db.TurnRunning {
		t.Errorf("worktree session turnState = %v, want TurnRunning", got)
	}
	fake.mu.Lock()
	if slices.Contains(fake.dirHits, deleted) {
		t.Errorf("queried deleted worktree %q", deleted)
	}
	fake.mu.Unlock()

	// A failed worktree read must leave the port unseeded rather than
	// settle the sessions it could not see.
	fake.turnStatusDirCode = 500
	b := New(newTestDBWithSessions(t, []testSession{
		{id: "ses-worktree", directory: worktree, busy: true},
	}), nil, nil, ocapi.Auth{})

	ResetCaches()
	if b.SeedSessionStatusFromInstance(context.Background(), port, 0, []string{root}) {
		t.Fatal("SeedSessionStatusFromInstance reported success with a failed directory read")
	}
	if got := b.turns.turnStateForPort("ses-worktree", port); got != db.TurnUnobserved {
		t.Errorf("turnState after failed directory read = %v, want TurnUnobserved", got)
	}
}

// A turn blocked for over a day (e.g. on a permission after a tool-call step)
// has an old session and a last message with finish "tool-calls", which
// infers as a terminal state. OpenCode treats that finish as non-terminal, so
// the directory must still be read, or the session reads waiting while busy.
func TestSeedSessionStatusFromInstance_ReadsOldWorktreeWithOpenToolCallTurn(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "project")
	worktree := filepath.Join(base, ".worktrees", "project", "blocked")
	for _, dir := range []string{root, worktree} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	ResetCaches()
	fake := newOpencodeFake(t)
	fake.turnStatus = map[string]string{}
	fake.turnStatusByDir = map[string]map[string]string{worktree: {"ses-blocked": "busy"}}
	a := New(newTestDBWithSessions(t, []testSession{
		{id: "ses-blocked", directory: worktree, messageData: `{"role":"assistant","finish":"tool-calls"}`},
	}), nil, nil, ocapi.Auth{})

	port := fake.Port()
	if !a.SeedSessionStatusFromInstance(context.Background(), port, 0, []string{root}) {
		t.Fatal("SeedSessionStatusFromInstance reported failure")
	}
	if got := a.turns.turnStateForPort("ses-blocked", port); got != db.TurnRunning {
		t.Errorf("old open-turn worktree turnState = %v, want TurnRunning", got)
	}
}

// If the session list cannot be read, the worktree candidates are unknown;
// seeding from the root read alone would settle busy worktree sessions.
func TestSeedSessionStatusFromInstance_SessionListFailureLeavesPortUnseeded(t *testing.T) {
	ResetCaches()
	fake := newOpencodeFake(t)
	fake.turnStatus = map[string]string{}
	database := newTestDBWithSessions(t, nil)
	a := New(database, nil, nil, ocapi.Auth{})
	_ = database.Close()
	port := fake.Port()
	if a.SeedSessionStatusFromInstance(context.Background(), port, 0, []string{"/repo/project"}) {
		t.Fatal("SeedSessionStatusFromInstance reported success without a session list")
	}
	if got := a.turns.turnStateForPort("ses-worktree", port); got != db.TurnUnobserved {
		t.Errorf("turnState after failed session list = %v, want TurnUnobserved", got)
	}
}

// A failed snapshot must not mark the port seeded: treating every session
// on a wedged instance as settled would report finished turns as done.
// An event that lands while the snapshot is in flight describes a newer
// transition than the snapshot, so it must survive the seed.
func TestSeedSessionStatus_DoesNotClobberNewerEvent(t *testing.T) {
	a := newTestAdapter()
	ports := map[string]string{"/work": "7777"}
	seq := a.statusSeq()
	// The stream reports the turn starting while the snapshot is in flight.
	a.ObserveSessionStatus("7777", 0, "s1", "busy")
	// The snapshot, taken before that event, still shows nothing running.
	a.SeedSessionStatus("7777", 0, seq, map[string]string{})

	if got := a.turns.turnState("s1", "/work", ports); got != db.TurnRunning {
		t.Errorf("turnState = %v, want TurnRunning (the event is newer than the snapshot)", got)
	}
	// A later snapshot, taken after the event, is authoritative again.
	a.SeedSessionStatus("7777", 0, a.statusSeq(), map[string]string{})
	if got := a.turns.turnState("s1", "/work", ports); got != db.TurnSettled {
		t.Errorf("turnState after a fresh snapshot = %v, want TurnSettled", got)
	}
}

// --- Sessions() overlay ---
