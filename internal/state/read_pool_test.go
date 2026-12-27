package state

import (
	"context"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/sessionfailure"
)

// A long write transaction holds state.db's only writer connection. Read-only
// methods must use the separate read pool and observe the last committed
// snapshot instead of queueing behind the writer.
func TestReadsProceedWhileWriteTransactionIsOpen(t *testing.T) {
	database := openTestStateDB(t)
	ctx := t.Context()
	if err := database.SetSetting(ctx, "committed", "yes"); err != nil {
		t.Fatal(err)
	}
	if err := database.PinSession(ctx, "opencode", "pinned"); err != nil {
		t.Fatal(err)
	}
	if _, err := database.RecordTurnFailure(ctx, "opencode", sessionfailure.Failure{SessionID: "s", EventID: "failed", Message: "failed", OccurredAt: 1}); err != nil {
		t.Fatal(err)
	}

	tx, err := database.SQL().BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `INSERT INTO setting (key, value, updated_at) VALUES ('uncommitted', 'no', 1)`); err != nil {
		t.Fatal(err)
	}

	readCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	value, ok, err := database.GetSetting(readCtx, "committed")
	if err != nil || !ok || value != "yes" {
		t.Fatalf("GetSetting during write transaction = %q, %v, %v", value, ok, err)
	}
	if _, ok, err := database.GetSetting(readCtx, "uncommitted"); err != nil || ok {
		t.Fatalf("read pool observed an uncommitted write: ok=%v err=%v", ok, err)
	}
	flags, err := database.SidebarFlags(readCtx, []Key{k("opencode", "pinned")}, nil)
	if err != nil || flags.Pinned[k("opencode", "pinned")] == 0 {
		t.Fatalf("SidebarFlags during write transaction = %+v, %v", flags.Pinned, err)
	}
	if _, err := database.ListInboxItems(readCtx); err != nil {
		t.Fatalf("ListInboxItems during write transaction: %v", err)
	}
	if _, err := database.PermissionApprovalStats(readCtx, 0, ""); err != nil {
		t.Fatalf("PermissionApprovalStats during write transaction: %v", err)
	}
	if _, err := database.SnoozedSessions(readCtx); err != nil {
		t.Fatalf("SnoozedSessions during write transaction: %v", err)
	}
	if _, err := database.PinnedSessions(readCtx); err != nil {
		t.Fatalf("PinnedSessions during write transaction: %v", err)
	}
	if failures, err := database.TurnFailures(readCtx, "opencode", "s", 0); err != nil || len(failures) != 1 {
		t.Fatalf("TurnFailures during write transaction = %+v, %v", failures, err)
	}

	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if value, ok, err := database.GetSetting(ctx, "uncommitted"); err != nil || !ok || value != "no" {
		t.Fatalf("read after commit = %q, %v, %v; want the committed write", value, ok, err)
	}
}

// Display-only lists must not wait for the writer either. Queue, running-run and
// single-routine reads are absent on purpose: they decide what to dispatch or
// feed an update, so they stay on the writer.
func TestDisplayReadsProceedWhileWriteTransactionIsOpen(t *testing.T) {
	d := openTestStateDB(t)
	if _, err := d.db.Exec(`
		INSERT INTO setting (key, value, updated_at) VALUES ('session.halt.latest.s', 's', 1);
		INSERT INTO session_creator (platform, session_id, creator_platform, creator_session_id, created_at) VALUES ('p', 's', 'p', 'parent', 1);
		INSERT INTO agent_user_wait (platform, session_id, kind, request_id, started_at, resolved_at) VALUES ('p', 's', 'question', 'r', 1, 2);
		INSERT INTO database_size_sample (database, sampled_at, size_bytes) VALUES ('state', 1, 1);`); err != nil {
		t.Fatal(err)
	}
	routine := Routine{ID: "routine", Name: "routine", Prompt: "p", Directory: "/repo", SessionMode: "new", ScheduleKind: "manual"}
	if err := d.CreateRoutine(t.Context(), routine); err != nil {
		t.Fatal(err)
	}
	if _, claimed, err := d.ClaimRoutineRun(t.Context(), RoutineRun{ID: "run", RoutineID: routine.ID, State: "running", OccurrenceAt: 1, CreatedAt: 1}); err != nil || !claimed {
		t.Fatalf("claiming run: %v %v", claimed, err)
	}
	if err := d.LinkRoutineRun(t.Context(), "run", "p", "s", 1, false); err != nil {
		t.Fatal(err)
	}

	tx, err := d.db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	for name, read := range map[string]func(context.Context) (int, error){
		"SessionHalts": func(ctx context.Context) (int, error) { got, err := d.SessionHalts(ctx); return len(got), err },
		"SessionCreators": func(ctx context.Context) (int, error) {
			got, err := d.SessionCreators(ctx, []Key{k("p", "s")})
			return len(got), err
		},
		"AgentUserWaits": func(ctx context.Context) (int, error) {
			got, err := d.AgentUserWaits(ctx, "p", 0, 10)
			return len(got), err
		},
		"DatabaseSizeSamples": func(ctx context.Context) (int, error) {
			got, err := d.DatabaseSizeSamples(ctx, 0)
			return len(got), err
		},
		"ListRoutines": func(ctx context.Context) (int, error) { got, err := d.ListRoutines(ctx, false); return len(got), err },
		"ListRoutineRuns": func(ctx context.Context) (int, error) {
			got, err := d.ListRoutineRuns(ctx, routine.ID)
			return len(got), err
		},
		"ListRoutineRunsPage": func(ctx context.Context) (int, error) {
			got, err := d.ListRoutineRunsPage(ctx, routine.ID, 5, RoutineRunCursor{})
			return len(got), err
		},
		"LatestRoutineRuns": func(ctx context.Context) (int, error) { got, err := d.LatestRoutineRuns(ctx); return len(got), err },
		"RoutineSessionsFor": func(ctx context.Context) (int, error) {
			got, err := d.RoutineSessionsFor(ctx, []Key{k("p", "s")})
			return len(got), err
		},
	} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
			defer cancel()
			if n, err := read(ctx); err != nil || n != 1 {
				t.Fatalf("read during write transaction = %d rows, %v; want 1", n, err)
			}
		})
	}
}

// The read pool must refuse writes so a method mistakenly routed to it fails
// loudly instead of bypassing the single-writer connection.
func TestReadPoolIsReadOnly(t *testing.T) {
	database := openTestStateDB(t)
	if _, err := database.reader().ExecContext(t.Context(), `INSERT INTO setting (key, value, updated_at) VALUES ('x', 'y', 1)`); err == nil {
		t.Fatal("write through the read pool succeeded")
	}
}
