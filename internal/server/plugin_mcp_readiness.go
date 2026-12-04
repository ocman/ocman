package server

import (
	"context"
	"errors"

	"github.com/ocman/ocman/internal/platforms"
)

func (s *Server) checkPluginToolRuntime(ctx context.Context, platformID, endpoint, directory string) error {
	adapter, ok := s.registry.Get(platforms.ID(platformID))
	if !ok {
		return platforms.ErrPlatformUnreachable
	}
	if adapter.ID().Base() != platforms.OpenCodeID {
		return nil // other runtimes receive their MCP configuration from Ocman
	}
	probe, ok := adapter.(interface {
		CheckToolRuntime(context.Context, string, string, string, bool) error
	})
	if !ok {
		return platforms.ErrUnsupported
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-s.pluginMCPReady:
	}
	if p := s.sessionPreparation; p != nil {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-p.readyCh:
		}
	}
	if reason := s.mcpUnavailableReason(); reason != "" {
		return errors.New(reason)
	}
	return probe.CheckToolRuntime(ctx, endpoint, directory, s.mcpServerURL(), s.mcpAddr != "")
}
