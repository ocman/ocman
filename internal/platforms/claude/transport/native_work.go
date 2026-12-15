package claudecode

import (
	"context"
	"fmt"

	"github.com/ocman/ocman/internal/hostsvc/local"
	"github.com/ocman/ocman/internal/ocruntime"
	"github.com/ocman/ocman/internal/platforms"
	claudeprovider "github.com/ocman/ocman/internal/platforms/claude/provider"
	"github.com/ocman/ocman/internal/platforms/provider"
)

var _ platforms.NativeWorkController = (*claudePlatform)(nil)

// NativeWork lists the session-scoped schedules held by the Claude process
// that runs the session, through the supervisor that owns it. A session no
// supervisor can run reports none.
func (p *claudePlatform) NativeWork(ctx context.Context, id string) ([]platforms.NativeWork, error) {
	a, err := p.nativeWorkOwner(ctx, id)
	if err != nil {
		return nil, err
	}
	if a == nil {
		return []platforms.NativeWork{}, nil
	}
	return a.NativeWork(ctx, id)
}

// StopNativeWork ends only this session's Claude process in its supervisor.
func (p *claudePlatform) StopNativeWork(ctx context.Context, id string, ids []string) error {
	a, err := p.nativeWorkOwner(ctx, id)
	if err != nil || a == nil {
		return err
	}
	return a.StopNativeWork(ctx, id, ids)
}

// nativeWorkOwner resolves the supervisor executing id, never the browsing
// supervisor: that one advertises native work but runs no child, so its
// empty answer is no proof. An owned session whose recorded supervisor is
// not attached yet is probed there. A nil adapter means no child can run.
func (p *claudePlatform) nativeWorkOwner(ctx context.Context, id string) (*provider.Adapter, error) {
	a, owned, err := p.projects.route(ctx, id, false)
	if err != nil || a != nil || !owned {
		return a, err
	}
	return p.projects.persistedOwner(ctx, id)
}

// persistedOwner attaches the recorded supervisor of an owned session. It
// fails closed while that supervisor is tracked but cannot be reached; only
// no tracked supervisor, or one proven dead, means no child runs.
func (c *claudeProjects) persistedOwner(ctx context.Context, id string) (*provider.Adapter, error) {
	unreachable := func(err error) error {
		return fmt.Errorf("%w: reading the Claude supervisor that runs session %s: %w", platforms.ErrPlatformUnreachable, id, err)
	}
	root, _ := claudeprovider.OwnedProjectRoot(c.statePath, id)
	if root == "" { // legacy ownership records predate projectRoot
		dir, _ := claudeprovider.OwnedDirectory(c.statePath, id)
		var err error
		if root, err = local.ProviderRoot(ctx, dir); err != nil {
			return nil, unreachable(err)
		}
	}
	if c.mgr == nil || c.mgr.State == nil || c.mgr.Runtime == nil {
		return nil, unreachable(fmt.Errorf("no supervisor manager"))
	}
	row, found, err := c.mgr.State.GetManagedProvider(ctx, c.mgr.Runtime.PlatformID, root)
	if err != nil {
		return nil, unreachable(err)
	}
	if !found {
		return nil, nil
	}
	inst := &ocruntime.Instance{Endpoint: row.Endpoint, Kind: row.Kind, ID: row.RuntimeID, PID: row.PID, RepoRoot: root}
	if alive, err := c.mgr.Runtime.Alive(ctx, inst); err == nil && !alive {
		return nil, nil
	}
	if err := c.mgr.Runtime.Probe(ctx, inst); err != nil {
		return nil, unreachable(err)
	}
	a, err := c.attach(ctx, root, row.Endpoint)
	if err != nil {
		return nil, unreachable(err)
	}
	return a, nil
}
