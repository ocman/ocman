package server

import (
	"context"
	"errors"
	"testing"

	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/platforms/platformtest"
)

type toolProbePlatform struct {
	platformtest.Fake
	probe func(endpoint, directory, mcpURL string, reconnect bool) error
}

func (p *toolProbePlatform) CheckToolRuntime(_ context.Context, endpoint, directory, mcpURL string, reconnect bool) error {
	return p.probe(endpoint, directory, mcpURL, reconnect)
}

func TestNamedPluginToolRuntimeWaitsForStartupAndUsesSelectedConnection(t *testing.T) {
	const key = "cnx_work"
	s := testServer(t)
	s.registry = platforms.NewRegistry()
	s.addr = "127.0.0.1:8229"
	calls := 0
	adapter := &toolProbePlatform{Fake: platformtest.Fake{PlatformID: string(platforms.OpenCodeID)}, probe: func(endpoint, directory, mcpURL string, reconnect bool) error {
		calls++
		if endpoint != "http://127.0.0.1:4567" || directory != "/review" || mcpURL != "http://127.0.0.1:8229/mcp" || reconnect {
			t.Errorf("unexpected probe: %s %s %s reconnect=%v", endpoint, directory, mcpURL, reconnect)
		}
		return nil
	}}
	if err := s.registry.RegisterConnection(key, adapter); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := s.checkPluginToolRuntime(ctx, key, "http://127.0.0.1:4567", "/review"); !errors.Is(err, context.Canceled) || calls != 0 {
		t.Fatalf("before startup: calls=%d err=%v", calls, err)
	}
	close(s.pluginMCPReady)
	if err := s.checkPluginToolRuntime(t.Context(), key, "http://127.0.0.1:4567", "/review"); err != nil || calls != 1 {
		t.Fatalf("after startup: calls=%d err=%v", calls, err)
	}
}
