package idleprojects

// This file pins the pre-projection sweep as the parity reference for the
// projection-based rewrite. The reference is a faithful copy of the code that
// shipped on main: it lists the platform's full inventory every pass, resolves
// membership per distinct session directory every pass, and probes the queue of
// every member session under an idle-eligible root one query at a time. It is
// only ever run from parity tests against a temporary database.

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/hostsvc"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/state"
	log "github.com/sirupsen/logrus"
)

type legacyModule struct {
	store   *state.DB
	targets func() []Target
	idle    map[state.Key]observation
}

func (m *legacyModule) sweep(ctx context.Context, now time.Time) error {
	timeout, err := m.timeout(ctx)
	if err != nil || timeout == 0 {
		clear(m.idle)
		return err
	}
	next := map[state.Key]observation{}
	defer func() { m.idle = next }()
	for _, target := range m.targets() {
		roots, err := target.Runtime.ManagedIdleProjects(ctx)
		if err != nil {
			return err
		}
		if len(roots) == 0 {
			continue
		}
		inventory, err := legacyInventory(ctx, target)
		if err != nil {
			continue
		}
		for _, root := range roots {
			key := state.Key{Platform: string(target.Platform.ID()), SessionID: root}
			_, stamp, idle, err := m.eligibleInventory(ctx, target, root, false, inventory)
			if err != nil {
				continue
			}
			if !idle {
				continue
			}
			observed := m.idle[key]
			if observed.since.IsZero() || observed.stamp != stamp {
				observed = observation{since: now, stamp: stamp}
			}
			next[key] = observed
			if now.Sub(observed.since) < timeout {
				continue
			}
			stopped, err := target.Runtime.CullIdleProject(ctx, root, func(ctx context.Context) (bool, error) {
				_, current, idle, err := m.eligible(ctx, target, root, true)
				return idle && current == stamp, err
			})
			if err != nil {
				log.WithError(err).WithField("project", root).Warn("idle projects: stopping instance")
			}
			delete(next, key)
			if stopped {
				log.WithFields(log.Fields{"project": root, "platform": key.Platform}).Info("idle projects: stopped instance")
			}
		}
	}
	return nil
}

func (m *legacyModule) timeout(ctx context.Context) (time.Duration, error) {
	value, _, err := m.store.GetSetting(ctx, setting)
	if err != nil || value == "" {
		return 0, err
	}
	minutes, err := strconv.Atoi(value)
	if err != nil || minutes < 0 || minutes > 43200 {
		return 0, fmt.Errorf("invalid idle project timeout %q", value)
	}
	return time.Duration(minutes) * time.Minute, nil
}

func legacyInventory(ctx context.Context, target Target) (inventory, error) {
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
		root, err := target.Runtime.ProjectRoot(ctx, directory)
		resolved[directory] = resolution{root, err}
		return root, err
	}
	all, err := target.Platform.Sessions(ctx, "", 0)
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

func (m *legacyModule) eligible(ctx context.Context, target Target, root string, fresh bool) ([]db.Session, string, bool, error) {
	inventory, err := legacyInventory(ctx, target)
	if err != nil {
		return nil, "", false, err
	}
	return m.eligibleInventory(ctx, target, root, fresh, inventory)
}

func (m *legacyModule) eligibleInventory(ctx context.Context, target Target, root string, fresh bool, inventory inventory) ([]db.Session, string, bool, error) {
	platform := target.Platform
	var sessions []db.Session
	for _, session := range inventory.sessions[root] {
		if reader, ok := platform.(platforms.LifecycleReader); fresh && ok {
			lifecycle, err := reader.SessionLifecycle(ctx, session.ID)
			if err != nil {
				return nil, "", false, err
			}
			if lifecycle == nil {
				return nil, "", false, nil
			}
			session.Status = lifecycle.Status
			session.TimeUpdated = max(session.TimeUpdated, lifecycle.LatestMessageCreated)
		} else if fresh {
			detail, err := platform.Session(ctx, session.ID, 1, 0)
			if err != nil {
				return nil, "", false, err
			}
			if detail == nil || detail.Session == nil {
				return nil, "", false, nil
			}
			session = *detail.Session
			for _, child := range detail.SessionTree {
				if active(child.Status) {
					return nil, "", false, nil
				}
			}
		}
		if active(session.Status) {
			return nil, "", false, nil
		}
		sessions = append(sessions, session)
	}
	// Read intent and work claims after the live reads: opening a session or
	// claiming a routine while those requests are in flight must prevent culling.
	archives, err := m.store.ArchivedSessions(ctx)
	if err != nil {
		return nil, "", false, err
	}
	routines, err := m.store.RoutineSessions(ctx)
	if err != nil {
		return nil, "", false, err
	}
	factory, err := m.store.FactorySessions(ctx)
	if err != nil {
		return nil, "", false, err
	}
	if work, err := m.backgroundWork(ctx, root, inventory.resolve); err != nil || work {
		return nil, "", false, err
	}
	var stamps []string
	for _, session := range sessions {
		key := state.Key{Platform: string(platform.ID()), SessionID: session.ID}
		archived, exists := archives[key]
		normal := session.ParentID == "" && routines[key] == "" && factory[key] == "" && !strings.HasSuffix(session.Title, " subagent)")
		if normal && (!exists || session.TimeUpdated > archived) {
			return nil, "", false, nil
		}
		queued, err := m.store.ListQueuedMessages(ctx, key.Platform, key.SessionID)
		if err != nil {
			return nil, "", false, err
		}
		if len(queued) != 0 {
			return nil, "", false, nil
		}
		stamps = append(stamps, fmt.Sprintf("%s:%d:%d", session.ID, session.TimeUpdated, archived))
	}
	slices.Sort(stamps)
	return sessions, strings.Join(stamps, ";"), len(sessions) != 0, nil
}

func (m *legacyModule) backgroundWork(ctx context.Context, root string, resolve func(string) (string, error)) (bool, error) {
	runs, err := m.store.ListRunningRoutineRuns(ctx)
	if err != nil {
		return false, err
	}
	for _, run := range runs {
		if state.NormalizeRemoteID(run.RemoteID) == state.LocalRemoteID {
			owner, err := resolve(run.Directory)
			if err != nil {
				return false, err
			}
			if owner == root {
				return true, nil
			}
		}
	}
	attempts, err := m.store.ListFactoryAttempts(ctx, "")
	if err != nil {
		return false, err
	}
	for _, attempt := range attempts {
		if attempt.Phase == "prepared" || attempt.Phase == "active" || attempt.Phase == "stopping" {
			for _, directory := range append([]string{attempt.FrozenPolicy.Repository}, attempt.FrozenPolicy.Projects...) {
				if directory == "" {
					continue
				}
				owner, err := resolve(directory)
				if err != nil {
					return false, err
				}
				if owner == root {
					return true, nil
				}
			}
		}
	}
	return false, nil
}
