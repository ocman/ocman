package routines

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"testing/synctest"
	"time"

	mcplib "github.com/mark3labs/mcp-go/mcp"
	log "github.com/sirupsen/logrus"
	logtest "github.com/sirupsen/logrus/hooks/test"

	"github.com/ocman/ocman/internal/module"
	"github.com/ocman/ocman/internal/state"
	"github.com/ocman/ocman/internal/state/statetest"
	"github.com/ocman/ocman/internal/tasksvc"
)

func TestModuleRunStopsWithContext(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	NewModule(Deps{Store: newHarness(t).db}).Run(ctx)
}

// The shared loop recovery keeps the scheduler alive and never logs the value.
func TestModuleRunSurvivesPanickingTicks(t *testing.T) {
	oldHooks := log.StandardLogger().ReplaceHooks(make(log.LevelHooks))
	t.Cleanup(func() { log.StandardLogger().ReplaceHooks(oldHooks) })
	hook := logtest.NewGlobal()
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), tickInterval+time.Second)
		defer cancel()
		(&Module{svc: &Service{}}).Run(ctx) // nil store panics inside Tick
	})
	entries := hook.AllEntries()
	if len(entries) != 2 {
		t.Fatalf("%d ticks logged a panic, want 2", len(entries))
	}
	for _, entry := range entries {
		if entry.Data["loop"] != "routines" || entry.Data["panic"] != nil || entry.Data["type"] == nil || entry.Data["stack"] == nil {
			t.Fatalf("entry = %+v", entry.Data)
		}
	}
}

func TestPanickingTickFailsItsJobReceipt(t *testing.T) {
	store := statetest.Open(t, tasksvc.Schema)
	tasks := tasksvc.New(store, 1)
	if err := tasks.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	defer tasks.Stop()
	ctx, cancel := context.WithTimeout(module.WithScheduleObserver(t.Context(), tasks), 10*time.Second)
	done := make(chan struct{})
	go func() { defer close(done); (&Module{svc: &Service{}}).Run(ctx) }() // nil store panics inside Tick
	defer func() { cancel(); <-done }()
	for {
		rows, err := tasks.List(ctx, "", "schedule.routines", 1)
		if err != nil {
			t.Fatal(err)
		}
		if len(rows) == 1 && rows[0].FinishedAt != 0 {
			if rows[0].Status != tasksvc.Failed || rows[0].Error != "scheduled task panicked" {
				t.Fatalf("receipt = %s %q, want a failure without the panic value", rows[0].Status, rows[0].Error)
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestRoutineToolErrorMessages(t *testing.T) {
	for err, want := range map[error]string{
		fmt.Errorf("bad: %w", ErrValidation): "bad: " + ErrValidation.Error(),
		state.ErrRoutineNotFound:             "routine not found",
		ErrNameConflict:                      "routine name already exists",
		state.ErrRoutineRunActive:            "routine already has an active shared-session run",
		errors.New("disk on fire"):           "routine request failed",
	} {
		res := routineToolError(t.Context(), mcplib.CallToolRequest{}, err)
		if !res.IsError || len(res.Content) != 1 || res.Content[0].(mcplib.TextContent).Text != want {
			t.Errorf("%v → %+v, want %q", err, res, want)
		}
	}
}
