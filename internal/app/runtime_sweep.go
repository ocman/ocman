package app

import (
	"context"
	"path/filepath"

	log "github.com/sirupsen/logrus"

	"github.com/ocman/ocman/internal/ocruntime"
	"github.com/ocman/ocman/internal/platformconnections"
	"github.com/ocman/ocman/internal/platforms/claude/provider"
)

// sweepRuntimeLeftovers removes what stopped supervisors left behind: runtime
// directories with spooled conversation content and Claude configs with the
// MCP bearer token. A normal stop cleans up after itself; this covers crashes
// and earlier versions. An unreadable inventory deletes nothing.
func sweepRuntimeLeftovers(ctx context.Context, connections *platformconnections.Store, dataDir string) {
	managed, err := connections.ManagedRuntimeIDs(ctx)
	if err != nil {
		if ctx.Err() == nil {
			log.WithError(err).Warn("listing managed supervisors; keeping leftover runtime directories")
		}
		return
	}
	runtimes := filepath.Join(dataDir, "p")
	removed, err := ocruntime.SweepInstances(ctx, runtimes, managed)
	if removed > 0 {
		log.WithField("count", removed).Info("removed leftover supervisor directories")
	}
	if err != nil && ctx.Err() == nil {
		log.WithError(err).Warn("removing leftover supervisor directories")
	}
	if err := claudeprovider.SweepMCPConfigs(ctx, dataDir, runtimes); err != nil && ctx.Err() == nil {
		log.WithError(err).Warn("removing leftover Claude MCP configs")
	}
}
