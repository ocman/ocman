package routines

import (
	"context"
	"errors"
	"fmt"
	"testing"

	mcplib "github.com/mark3labs/mcp-go/mcp"

	"github.com/ocman/ocman/internal/state"
)

func TestModuleRunStopsWithContext(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	NewModule(Deps{Store: newHarness(t).db}).Run(ctx)
}

func TestModuleTickRecoversPanic(t *testing.T) {
	(&Module{svc: &Service{}}).tick(t.Context()) // nil store panics inside Tick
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
