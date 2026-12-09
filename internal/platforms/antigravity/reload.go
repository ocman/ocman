package antigravity

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/ocman/ocman/internal/ocruntime"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/platforms/provider"
	"github.com/ocman/ocman/internal/state"
)

var _ platforms.ReloadIdleReader = (*Platform)(nil)

// ReloadIdle reads supervisor ownership rather than the runtime inventory,
// which is empty while a supervisor is recovering, draining or not attached.
// Any of those may still own a turn or a pending prompt, so they fail closed.
func (p *Platform) ReloadIdle(ctx context.Context) (bool, error) {
	r := p.runtime
	if r == nil {
		return true, nil
	}
	select {
	case r.ensureSem <- struct{}{}:
	default:
		// A recovery, drain or launch is in progress.
		return false, nil
	}
	defer r.unlockEnsure()
	r.mu.Lock()
	// With the gate free, a draining adapter is left from an interrupted
	// replacement. The persisted row names the supervisor that still owns
	// turns: the old one, or a successor launched before the interruption.
	attached, endpoint := r.adapter != nil && !r.draining, r.endpoint
	r.mu.Unlock()
	var row state.ManagedInstance
	if !attached {
		var exists bool
		var err error
		row, exists, err = r.manager.State.GetManagedProvider(ctx, ID, r.root)
		if err != nil || !exists {
			return err == nil, err
		}
		endpoint = row.Endpoint
	}
	// A temporary reader has no approval rules, so prompts the attached
	// adapter would auto-answer still block detach.
	a, err := provider.New(ctx, strings.TrimPrefix(endpoint, "unix://"))
	if err != nil {
		if attached {
			return false, err
		}
		alive, aliveErr := r.manager.Runtime.Alive(ctx, &ocruntime.Instance{Endpoint: row.Endpoint, Kind: row.Kind, ID: row.RuntimeID, PID: row.PID, RepoRoot: r.root})
		if aliveErr != nil || alive {
			return false, fmt.Errorf("cannot inspect the Antigravity supervisor: %w", errors.Join(err, aliveErr))
		}
		return true, nil
	}
	defer a.Close()
	return supervisorIdle(ctx, a)
}

func supervisorIdle(ctx context.Context, a *provider.Adapter) (bool, error) {
	if a.ID() != ID || !a.Capabilities().RespondPermission || !a.Capabilities().RespondQuestion {
		return false, errors.New("the Antigravity supervisor cannot report pending prompts")
	}
	rows, err := a.RuntimeSessions(ctx)
	if err != nil {
		return false, err
	}
	for _, row := range rows {
		if platforms.ReloadSessionActive(row) {
			return false, nil
		}
		permissions, err := a.RefreshPermissions(ctx, row.ID)
		if err != nil {
			return false, err
		}
		questions, err := a.RefreshQuestions(ctx, row.ID)
		if err != nil {
			return false, err
		}
		if len(permissions) != 0 || len(questions) != 0 {
			return false, nil
		}
	}
	return true, ctx.Err()
}
