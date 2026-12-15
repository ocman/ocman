package codextransport

import (
	"context"

	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/platforms/provider"
)

var _ platforms.NativeWorkController = (*Platform)(nil)

// NativeWork lists the session's running Codex goal through the supervisor.
func (p *Platform) NativeWork(ctx context.Context, id string) ([]platforms.NativeWork, error) {
	var work []platforms.NativeWork
	err := p.do(ctx, func(a *provider.Adapter) error {
		var err error
		work, err = a.NativeWork(ctx, id)
		return err
	})
	return work, err
}

// StopNativeWork pauses the session's goal; other sessions are untouched.
func (p *Platform) StopNativeWork(ctx context.Context, id string, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	return p.do(ctx, func(a *provider.Adapter) error { return a.StopNativeWork(ctx, id, ids) })
}
