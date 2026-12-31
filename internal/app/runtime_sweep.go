package app

import (
	"context"
	"path/filepath"

	log "github.com/sirupsen/logrus"

	"github.com/ocman/ocman/internal/hostsvc/local"
	"github.com/ocman/ocman/internal/platformconnections"
	"github.com/ocman/ocman/internal/platforms/claude/provider"
)

// sweepRuntimeLeftovers removes what stopped supervisors left behind: runtime
// directories with spooled conversation content and Claude configs with the
// MCP bearer token. A failed runtime sweep, such as an unreadable inventory,
// leaves the configs for the next start too.
func sweepRuntimeLeftovers(ctx context.Context, connections *platformconnections.Store, dataDir string) {
	runtimes := filepath.Join(dataDir, "p")
	removed, err := local.SweepProviderRuntimes(ctx, connections, runtimes)
	if removed > 0 {
		log.WithField("count", removed).Info("removed leftover supervisor directories")
	}
	if err != nil && ctx.Err() == nil {
		log.WithError(err).Warn("removing leftover supervisor directories")
	}
	if err != nil {
		return
	}
	if err := claudeprovider.SweepMCPConfigs(ctx, dataDir, runtimes); err != nil && ctx.Err() == nil {
		log.WithError(err).Warn("removing leftover Claude MCP configs")
	}
}

// upgradeCodexAdapter brings an outdated Codex adapter up to date in the
// background, so that an ocman update also updates the adapter it expects.
func upgradeCodexAdapter(ctx context.Context, connections *platformconnections.Store) {
	local.New(local.Deps{ConnectionStore: connections}).UpgradeCodexAdapter(ctx)
}
