package codexprovider

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/ocman/ocman/internal/platforms"
	codexappserver "github.com/ocman/ocman/internal/platforms/codex/appserver"
	"github.com/ocman/ocman/internal/providerprotocol"
	"github.com/ocman/ocman/internal/providersupervisor"
)

// Codex schedules no timers or wake-ups of its own: clock/sleep waits inside
// the running turn and background terminals belong to their turn. The one
// piece of self-continuing work is a thread goal (/goal): while it is active,
// Codex starts another turn after each one until the goal is complete. The
// native reader reports it with thread/goal/get, and codex-acp pauses it
// through its _session/goal extension, which keeps the objective.
const goalWorkID = "codex-goal"

const goalControlMethod = "_session/goal"

func (a *acpExecution) serveNativeWork(w http.ResponseWriter, r *http.Request) bool {
	rest, ok := strings.CutPrefix(r.URL.Path, "/sessions/")
	id, ok2 := strings.CutSuffix(rest, "/native-work")
	if !ok || !ok2 || id == "" || strings.Contains(id, "/") {
		return false
	}
	ctx, cancel := context.WithTimeout(r.Context(), rpcTimeout)
	defer cancel()
	switch r.Method {
	case http.MethodGet:
		work, err := a.nativeWork(ctx, id)
		reply(w, work, err)
	case http.MethodPost:
		var req providerprotocol.StopNativeWorkRequest
		err := providersupervisor.Decode(r, &req)
		if err == nil {
			err = a.stopNativeWork(ctx, id, req.IDs)
		}
		reply(w, nil, err)
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
	return true
}

// goal reads the thread's goal without loading it for execution. A CLI with
// goals disabled or unsupported has none; any other failure is returned.
func (a *acpExecution) goal(ctx context.Context, id string) (*codexappserver.ThreadGoal, error) {
	native, _, err := a.b.conn(ctx)
	if err != nil {
		return nil, err
	}
	goal, err := native.ReadThreadGoal(ctx, id)
	if goalsUnavailable(err) {
		return nil, nil
	}
	return goal, err
}

func goalsUnavailable(err error) bool {
	var rpc *codexappserver.RPCError
	if !errors.As(err, &rpc) {
		return false
	}
	return rpc.Code == -32601 || strings.Contains(rpc.Message, "goals feature is disabled")
}

// goalRuns reports a goal that starts turns now or once its usage limit
// allows; paused, blocked, complete and budget-limited goals start none.
func goalRuns(goal *codexappserver.ThreadGoal) bool {
	return goal != nil && (goal.Status == "active" || goal.Status == "usageLimited")
}

func (a *acpExecution) nativeWork(ctx context.Context, id string) ([]platforms.NativeWork, error) {
	goal, err := a.goal(ctx, id)
	if err != nil {
		return nil, err
	}
	if !goalRuns(goal) {
		return []platforms.NativeWork{}, nil
	}
	when := "starts another turn after each turn until the goal is complete"
	if goal.Status == "usageLimited" {
		when = "resumes when the usage limit allows, then continues until the goal is complete"
	}
	return []platforms.NativeWork{{ID: goalWorkID, Kind: "loop", Description: "Codex goal (/goal): " + goal.Objective, When: when}}, nil
}

// stopNativeWork pauses the goal through the execution adapter, loading the
// session there when needed, and returns once the goal no longer runs.
func (a *acpExecution) stopNativeWork(ctx context.Context, id string, ids []string) error {
	if !slices.Contains(ids, goalWorkID) {
		return nil
	}
	goal, err := a.goal(ctx, id)
	if err != nil || !goalRuns(goal) {
		return err
	}
	c, release, err := a.acquire(ctx, true)
	if err != nil {
		return err
	}
	defer release()
	if err := a.resume(ctx, c, id); err != nil {
		return err
	}
	if _, err := c.CallExtension(ctx, goalControlMethod, map[string]any{"sessionId": id, "action": "pause"}); err != nil {
		return fmt.Errorf("pausing Codex goal: %w", err)
	}
	if goal, err = a.goal(ctx, id); err != nil {
		return err
	}
	if goalRuns(goal) {
		return fmt.Errorf("codex goal for %s is still %s after pausing it", id, goal.Status)
	}
	return nil
}
