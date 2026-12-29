package app

import (
	"context"
	"flag"

	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/platforms/antigravity"
	"github.com/ocman/ocman/internal/platforms/claude/provider"
	"github.com/ocman/ocman/internal/platforms/claude/transport"
	codexprovider "github.com/ocman/ocman/internal/platforms/codex/provider"
	codextransport "github.com/ocman/ocman/internal/platforms/codex/transport"
	"github.com/ocman/ocman/internal/platforms/opencode/api"
	"github.com/ocman/ocman/internal/pricing"
	"github.com/ocman/ocman/internal/state"
)

// legacyPlatforms builds the migrated machine integrations that keep their
// original environment instead of a connection-scoped configuration.
var legacyPlatforms = map[string]func(context.Context, *state.DB, ocapi.Auth) platforms.Integration{
	claudeprovider.PlatformID: func(ctx context.Context, stateDB *state.DB, _ ocapi.Auth) platforms.Integration {
		addr := ""
		if f := flag.Lookup("mcp-addr"); f != nil {
			addr = f.Value.String()
		}
		return claudecode.New(ctx, stateDB, skillCatalog, addr, pricing.Load())
	},
	codexprovider.PlatformID: func(ctx context.Context, stateDB *state.DB, _ ocapi.Auth) platforms.Integration {
		return codextransport.New(ctx, codextransport.Config{Pricing: pricing.Load(), State: stateDB, DataDir: state.DefaultDataDir(), Version: version, Skills: skillCatalog, WaitForMCP: true})
	},
}

// newManagedAntigravity is a seam so tests can simulate a failed build.
var newManagedAntigravity = antigravity.NewManaged

func managedAntigravity(ctx context.Context, stateDB *state.DB, root, dataDir string) (platforms.Integration, error) {
	p, err := newManagedAntigravity(ctx, antigravity.Config{Root: root, DataDir: dataDir, State: stateDB, Version: version, Skills: skillCatalog, WaitForMCP: true})
	if err != nil {
		return nil, err
	}
	return p, nil
}
