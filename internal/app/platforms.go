package app

import (
	"context"
	"flag"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/platforms/antigravity"
	"github.com/ocman/ocman/internal/platforms/claude/provider"
	"github.com/ocman/ocman/internal/platforms/claude/transport"
	codexprovider "github.com/ocman/ocman/internal/platforms/codex/provider"
	codextransport "github.com/ocman/ocman/internal/platforms/codex/transport"
	"github.com/ocman/ocman/internal/platforms/opencode/api"
	opencodeplatform "github.com/ocman/ocman/internal/platforms/opencode/provider"
	"github.com/ocman/ocman/internal/pricing"
	"github.com/ocman/ocman/internal/server"
	"github.com/ocman/ocman/internal/state"
	log "github.com/sirupsen/logrus"
)

func embeddedSkills() map[string][]byte { return skillCatalog }

// knownPlatforms lists the valid values for the -platforms flag.
var knownPlatforms = map[string]func(context.Context, *db.DB, *state.DB, ocapi.Auth) platforms.Integration{
	string(opencodeplatform.PlatformID): func(_ context.Context, database *db.DB, stateDB *state.DB, auth ocapi.Auth) platforms.Integration {
		installLegacyOpenCodeSkills()
		return opencodeplatform.New(database, stateDB, pricing.Load(), auth)
	},
	claudeprovider.PlatformID: func(ctx context.Context, _ *db.DB, stateDB *state.DB, _ ocapi.Auth) platforms.Integration {
		addr := ""
		if f := flag.Lookup("mcp-addr"); f != nil {
			addr = f.Value.String()
		}
		return claudecode.New(ctx, stateDB, skillCatalog, addr, pricing.Load())
	},
	codexprovider.PlatformID: func(ctx context.Context, _ *db.DB, stateDB *state.DB, _ ocapi.Auth) platforms.Integration {
		return codextransport.New(ctx, codextransport.Config{State: stateDB, DataDir: state.DefaultDataDir(), Version: version, Skills: skillCatalog})
	},
	antigravity.ID: func(ctx context.Context, _ *db.DB, stateDB *state.DB, _ ocapi.Auth) platforms.Integration {
		p, err := managedAntigravity(ctx, stateDB, antigravity.DefaultDataDir(), state.DefaultDataDir())
		if err != nil {
			log.WithError(err).Warn("Antigravity integration unavailable")
			return nil
		}
		return p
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

// explicitIntegrations builds a -platforms selection. An explicitly selected
// Antigravity that cannot be built is reported to the doctor, not only logged.
func explicitIntegrations(ctx context.Context, enabled map[string]bool, database *db.DB, stateDB *state.DB, auth ocapi.Auth) ([]platforms.Integration, []server.StartupIssue) {
	var integrations []platforms.Integration
	var issues []server.StartupIssue
	for id, on := range enabled {
		if !on {
			continue
		}
		if id == antigravity.ID {
			p, err := managedAntigravity(ctx, stateDB, antigravity.DefaultDataDir(), state.DefaultDataDir())
			if err != nil {
				log.WithError(err).Error("Antigravity integration unavailable")
				issues = append(issues, server.StartupIssue{ID: server.IssueAntigravityUnavailable,
					Message: "Antigravity could not start: " + err.Error(),
					Hint:    "Check that Ocman's data directory and the Antigravity data directory are writable local directories, not symlinks, then restart ocman."})
				continue
			}
			integrations = append(integrations, p)
			continue
		}
		if p := knownPlatforms[id](ctx, database, stateDB, auth); p != nil {
			integrations = append(integrations, p)
		}
	}
	return integrations, issues
}
