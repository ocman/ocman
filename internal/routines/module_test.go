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

	"github.com/ocman/ocman/internal/state"
)

func TestModuleRunStopsWithContext(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	NewModule(Deps{Store: newHarness(t).db}).Run(ctx)
}

// The shared loop recovery keeps the scheduler alive and never logs the value.
func TestModuleRunSurvivesPanickingTicks(t *testing.T) {
	hook := logtest.NewGlobal()
	defer log.StandardLogger().ReplaceHooks(log.LevelHooks{})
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

func TestRoutineToolErrorMessages(t *testing.T) {
	for err, want := range map[error]string{
		fmt.Errorf("bad: %w", ErrValidation): "bad: " + ErrValidation.Error(),
		state.ErrRoutineNotFound:             "routine not found",
		ErrNameConflict:                      "routine name already exists",
		state.ErrRoutineRunActive:            "routine already has an active shared-session run",
		errors.New("disk on fire"):           "routine request failed",
	} {
		res := routineToolError(err)
		if !res.IsError || len(res.Content) != 1 || res.Content[0].(mcplib.TextContent).Text != want {
			t.Errorf("%v → %+v, want %q", err, res, want)
		}
	}
}
