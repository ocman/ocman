package codextransport

import (
	"context"
	"fmt"

	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/platforms/provider"
)

// ReloadIdle reads live supervisor ownership, not thread history. Accepted
// sends outlive their request leases, and prompts can remain after a turn ends.
// Unreadable attached or persisted supervisors must keep detachment fenced.
func (p *Platform) ReloadIdle(ctx context.Context) (bool, error) {
	p.ensureMu.Lock()
	defer p.ensureMu.Unlock()
	if p.mgr == nil {
		return false, fmt.Errorf("codex supervisor ownership is unavailable")
	}
	rows, err := p.cleanupRuntimeInventory(ctx)
	if err != nil {
		return false, err
	}
	for _, row := range rows {
		if platforms.ReloadSessionActive(row) {
			return false, nil
		}
	}
	// Runtime inventory provides turn state, but pending prompt flags are not
	// part of every surviving supervisor's rows. Read prompt ownership directly,
	// including persisted supervisors not yet attached by background recovery.
	adapter, endpoint, _, _ := p.slot.State()
	if adapter != nil {
		// A temporary reader has no approval rules. The attached adapter may
		// hide prompts currently being auto-answered, which still block detach.
		if idle, err := provider.EndpointReloadIdle(ctx, endpoint, "codex"); err != nil || !idle {
			return false, err
		}
	}
	return provider.ForEachPersistedSupervisor(ctx, "codex", p.mgr.State, p.mgr.Runtime, nil,
		func(_ string, a *provider.Adapter) (bool, error) {
			return provider.SupervisorReloadIdle(ctx, a, "codex")
		})
}

var _ platforms.ReloadIdleReader = (*Platform)(nil)
