package codextransport

import (
	"context"
	"fmt"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms/provider"
)

func (p *Platform) cleanupRuntimeInventory(ctx context.Context) ([]db.Session, error) {
	adapter, _, draining, closed := p.slot.State()
	if closed || draining {
		return nil, fmt.Errorf("codex supervisor is closed or draining")
	}
	var rows []db.Session
	if adapter != nil {
		var err error
		rows, err = adapter.RuntimeSessions(ctx)
		if err != nil {
			return nil, err
		}
	}
	if p.mgr != nil {
		if p.mgr.State != nil && p.mgr.Runtime == nil {
			return nil, fmt.Errorf("codex supervisor runtime unavailable")
		}
		persisted, err := provider.PersistedRuntimeSessions(ctx, "codex", p.mgr.State, p.mgr.Runtime)
		if err != nil {
			return nil, err
		}
		rows = append(rows, persisted...)
	}
	_, _, draining, closed = p.slot.State()
	if closed || draining {
		return nil, fmt.Errorf("codex supervisor is closed or draining")
	}
	return rows, nil
}
