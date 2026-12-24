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

func (p *claudePlatform) CleanToolFreeHelper(_ context.Context, id string) error {
	return claudeprovider.CleanToolFreeHelper(id)
}
