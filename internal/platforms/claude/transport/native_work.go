package claudecode

import (
	"context"

	"github.com/ocman/ocman/internal/platforms"
)

var _ platforms.NativeWorkController = (*claudePlatform)(nil)

// NativeWork lists the session-scoped schedules held by the Claude process
// that runs the session, through the supervisor that owns it. Browsing never
// runs a child, so a session without one reports none.
func (p *claudePlatform) NativeWork(ctx context.Context, id string) ([]platforms.NativeWork, error) {
	a, err := p.adapter(ctx, id, false)
	if err != nil {
		return nil, err
	}
	return a.NativeWork(ctx, id)
}

// StopNativeWork ends only this session's Claude process in its supervisor.
func (p *claudePlatform) StopNativeWork(ctx context.Context, id string, ids []string) error {
	a, err := p.adapter(ctx, id, false)
	if err != nil {
		return err
	}
	return a.StopNativeWork(ctx, id, ids)
}
