package codextransport

import (
	"context"
	"fmt"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms/provider"
)

func (p *Platform) cleanupRuntimeInventory(ctx context.Context) ([]db.Session, error) {
	if p.mgr == nil {
		return provider.SupervisorSessions(ctx, "codex", &p.slot, nil, nil)
	}
	if p.mgr.State != nil && p.mgr.Runtime == nil {
		return nil, fmt.Errorf("codex supervisor runtime unavailable")
	}
	return provider.SupervisorSessions(ctx, "codex", &p.slot, p.mgr.State, p.mgr.Runtime)
}
