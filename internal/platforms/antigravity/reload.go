package antigravity

import (
	"context"

	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/platforms/provider"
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
	// With the gate free, a draining adapter is left from an interrupted
	// replacement. The persisted row names the supervisor that still owns
	// turns: the old one, or a successor launched before the interruption.
	adapter, endpoint, draining, _ := r.slot.State()
	if adapter != nil && !draining {
		return provider.EndpointReloadIdle(ctx, endpoint, ID)
	}
	row, exists, err := r.manager.State.GetManagedProvider(ctx, ID, r.root)
	if err != nil || !exists {
		return err == nil, err
	}
	a, err := provider.DialPersistedSupervisor(ctx, ID, r.root, row, r.manager.Runtime)
	if err != nil || a == nil {
		return err == nil, err
	}
	defer a.Close()
	return provider.SupervisorReloadIdle(ctx, a, ID)
}
