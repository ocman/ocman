package acpbackend

import (
	"context"

	acp "github.com/coder/acp-go-sdk"
	acpexec "github.com/ocman/ocman/internal/platforms/acp"
)

func (b *backend) configure(ctx context.Context, c *acpexec.Client, sessionID, model string) error {
	if b.opts.Agent.Configure != nil {
		return b.opts.Agent.Configure(ctx, c, sessionID, model)
	}
	return configureModel(ctx, c, sessionID, model)
}

func configureModel(ctx context.Context, c *acpexec.Client, sessionID, ref string) error {
	model := acpexec.NormalizeModel(ref)
	if model == "" {
		return nil
	}
	_, err := c.SetConfigOption(ctx, acp.SetSessionConfigOptionRequest{
		ValueId: &acp.SetSessionConfigOptionValueId{
			SessionId: acp.SessionId(sessionID),
			ConfigId:  "model",
			Value:     acp.SessionConfigValueId(model),
		},
	})
	return err
}
