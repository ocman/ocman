package claudecode

import (
	"context"

	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/platforms/claude/provider"
)

func (p *claudePlatform) RunToolFreeHelper(ctx context.Context, req platforms.ToolFreeHelperRequest) (*platforms.ToolFreeHelperResult, error) {
	if p.connectionAccount {
		return claudeprovider.AccountToolFreeHelper(ctx, p.slots, p.cli, p.accountConfig(), req)
	}
	return claudeprovider.ToolFreeHelper(ctx, p.slots, p.cli, req)
}

// CleanToolFreeHelper has nothing to remove: the helper process ends with its
// caller and never saves a session.
func (p *claudePlatform) CleanToolFreeHelper(context.Context, string) error { return nil }
