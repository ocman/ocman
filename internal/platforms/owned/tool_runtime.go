package owned

import (
	"context"

	"github.com/ocman/ocman/internal/platforms"
)

func (a *Adapter) CheckToolRuntime(ctx context.Context, endpoint, directory, expectedURL string, reconnect bool) error {
	probe, ok := a.native.(interface {
		CheckToolRuntime(context.Context, string, string, string, bool) error
	})
	if !ok {
		return platforms.ErrUnsupported
	}
	return probe.CheckToolRuntime(ctx, endpoint, directory, expectedURL, reconnect)
}
