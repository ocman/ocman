package claudecode

import (
	"context"
	"fmt"

	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/platforms/provider"
)

// ReloadIdle never substitutes browsing status for an unreadable project.
func (p *claudePlatform) ReloadIdle(ctx context.Context) (bool, error) {
	sessions, err := p.Adapter.Sessions(ctx, "", 0)
	if err != nil {
		return false, err
	}
	for _, session := range sessions {
		if platforms.ReloadSessionActive(session) {
			return false, nil
		}
	}
	c := p.projects
	c.mu.Lock()
	adapters := make(map[string]*provider.Adapter, len(c.roots))
	for root, project := range c.roots {
		adapters[root] = project.adapter
	}
	replacing := len(c.draining) != 0
	c.mu.Unlock()
	if replacing {
		return false, fmt.Errorf("claude project supervisor recovery is still draining")
	}
	checkLive := func(root string, adapter *provider.Adapter) (bool, error) {
		live, err := adapter.LiveSessions(ctx)
		if err != nil {
			return false, fmt.Errorf("reading Claude supervisor for %s: %w", root, err)
		}
		for _, session := range live {
			if platforms.ReloadSessionActive(session) {
				return false, nil
			}
		}
		return true, nil
	}
	// Recovery attaches asynchronously. Read persisted supervisors too, rather
	// than treating an absent attachment as proof that its process is idle.
	if c.mgr != nil {
		var platformID string
		if c.mgr.Runtime != nil {
			platformID = c.mgr.Runtime.PlatformID
		}
		idle, err := provider.ForEachPersistedSupervisor(ctx, platformID, c.mgr.State, c.mgr.Runtime,
			func(root string) bool { return adapters[root] != nil }, checkLive)
		if err != nil || !idle {
			return false, err
		}
	}
	for root, adapter := range adapters {
		if idle, err := checkLive(root, adapter); err != nil || !idle {
			return false, err
		}
	}
	return true, nil
}
