package idleprojects

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/hostsvc"
	"github.com/ocman/ocman/internal/platforms"
)

// inventory is sweep-local. The stop callback always builds a new one, including
// directory membership, before making fresh lifecycle and intent reads.
type inventory struct {
	sessions map[string][]db.Session
	resolve  func(string) (string, error)
}

// A session's project root is stable while its directory exists, so only a new
// directory pays for a git probe. Successes are cached; misses and errors are
// re-probed every pass, keeping the fail-closed reads honest. The TTL bounds
// how long a moved or replaced checkout can group under its old root; inside
// that window the stale entry only ever blocks extra roots, and the fresh
// stop-callback inventory (which bypasses the cache) prevents a wrong cull.
const (
	probeTTL        = 30 * time.Minute
	maxProbeResults = 8192
)

type probeKey struct{ platform, directory string }

type probeResult struct {
	root      string
	expiresAt time.Time
}

func (m *Module) root(ctx context.Context, target Target, directory string, fresh bool) (string, error) {
	key := probeKey{platform: string(target.Platform.ID()), directory: directory}
	if !fresh {
		if hit, ok := m.probes[key]; ok && time.Until(hit.expiresAt) > 0 {
			return hit.root, nil
		}
	}
	root, err := target.Runtime.ProjectRoot(ctx, directory)
	if err == nil {
		m.rememberProbe(key, root)
	}
	return root, err
}

func (m *Module) rememberProbe(key probeKey, root string) {
	if len(m.probes) >= maxProbeResults {
		for stale, hit := range m.probes {
			if time.Until(hit.expiresAt) <= 0 {
				delete(m.probes, stale)
			}
		}
		if len(m.probes) >= maxProbeResults {
			m.probes = map[probeKey]probeResult{}
		}
	}
	m.probes[key] = probeResult{root: root, expiresAt: time.Now().Add(probeTTL)}
}

// projectInventory groups the local projection's sessions by managed root.
// The compact sidebar projection already carries directory, status and
// activity, so the sweep never lists the platform's full transcript inventory
// or settles statuses over the supervisor protocol. Membership still runs the
// authoritative ProjectRoot probe, but only per distinct uncached directory.
func projectInventory(ctx context.Context, m *Module, target Target, fresh bool) (inventory, error) {
	reader, ok := target.Platform.(platforms.SidebarReader)
	if !ok {
		return inventory{}, fmt.Errorf("platform %s has no local session projection", target.Platform.ID())
	}
	type resolution struct {
		root string
		err  error
	}
	resolved := map[string]resolution{}
	result := inventory{sessions: map[string][]db.Session{}}
	result.resolve = func(directory string) (string, error) {
		if found, ok := resolved[directory]; ok {
			return found.root, found.err
		}
		root, err := m.root(ctx, target, directory, fresh)
		resolved[directory] = resolution{root, err}
		return root, err
	}
	all, err := reader.SidebarSessions(ctx, platforms.SidebarQuery{CleanupInventory: true})
	if err != nil {
		return inventory{}, err
	}
	var history map[string]string
	historyRead := false
	for _, session := range all {
		owner, err := result.resolve(session.Directory)
		if errors.Is(err, hostsvc.ErrMissingProjectDirectory) {
			if !historyRead {
				history, err = target.Runtime.HistoricalSessionRoots(ctx)
				if err != nil {
					return inventory{}, err
				}
				historyRead = true
			}
			var owned bool
			owner, owned = history[session.ID]
			err = nil
			if owned && owner == "" {
				err = fmt.Errorf("historical project membership is unknown for session %s", session.ID)
			}
		}
		if err != nil {
			return inventory{}, err
		}
		result.sessions[owner] = append(result.sessions[owner], session)
	}
	return result, nil
}
