// Package idleprojects stops managed per-project instances after their normal
// sessions have been archived and all background work has settled.
package idleprojects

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
	"github.com/ocman/ocman/internal/httpx"
	"github.com/ocman/ocman/internal/module"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/state"
	log "github.com/sirupsen/logrus"
)

const setting = "projects.idle_timeout_minutes"

// A pass with no candidates under any managed root doubles the wait up to the
// cap, so an idle machine pays one cheap sweep per ten minutes instead of one
// per minute. This bounds the added cull latency: a root that becomes eligible
// between passes is first observed up to the cap later; a root already on the
// grace timer keeps the base cadence, so it is still culled within a base tick
// of its deadline. A settings change or a manual wake resets the cadence.
const (
	baseInterval = time.Minute
	maxInterval  = 10 * time.Minute
)

type Target struct {
	Platform platforms.Platform
	Runtime  hostsvc.IdleProjectRuntime
}

type Deps struct {
	Store   *state.DB
	Targets func() []Target
}

type observation struct {
	since time.Time
	stamp string
}

type Module struct {
	deps Deps
	// ponytail: process-local timers restart after ocman restarts. No migration
	// is needed for a cleanup optimization; persist only if restart churn matters.
	idle   map[state.Key]observation
	probes map[probeKey]probeResult
	wake   chan struct{}
	// Intervals are fields so tests shorten the cadence; production uses the
	// constants.
	interval, maxTick time.Duration
}

func New(deps Deps) *Module {
	return &Module{deps: deps, idle: map[state.Key]observation{}, probes: map[probeKey]probeResult{},
		wake: make(chan struct{}, 1), interval: baseInterval, maxTick: maxInterval}
}
func (m *Module) Name() string { return "idle-projects" }

func (m *Module) Routes(r module.Router) {
	m.settings().Mount(r.LocalSetting, "/api/settings/idle-project-timeout")
}

func (m *Module) Run(ctx context.Context) {
	defer module.StopSchedule(ctx, m.Name())
	interval := m.interval
	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-m.wake:
			interval = m.interval
		case <-timer.C:
		}
		interval = m.tick(ctx, interval)
		timer.Reset(interval)
	}
}

// tick runs one observed sweep pass and reports the next interval. Any work,
// uncertainty or failure keeps the base cadence; a demonstrably empty pass
// stretches exponentially up to the cap.
func (m *Module) tick(ctx context.Context, interval time.Duration) time.Duration {
	candidates := true // A cancelled or panicked pass must retry promptly.
	module.Scheduled(ctx, m.Name(), interval, func(ctx context.Context) {
		var err error
		candidates, err = m.sweep(ctx, time.Now())
		if err != nil {
			candidates = true
			module.ReportError(ctx, err)
			log.WithError(err).Warn("idle projects: sweep")
		}
	})
	if candidates {
		return m.interval
	}
	return min(interval*2, m.maxTick)
}

// wakeNow schedules an immediate pass at the base cadence. Non-blocking: one
// pending wake is enough.
func (m *Module) wakeNow() {
	select {
	case m.wake <- struct{}{}:
	default:
	}
}

func (m *Module) timeout(ctx context.Context) (time.Duration, error) {
	value, _, err := m.deps.Store.GetSetting(ctx, setting)
	if err != nil || value == "" {
		return 0, err
	}
	minutes, err := strconv.Atoi(value)
	if err != nil || minutes < 0 || minutes > 43200 {
		return 0, fmt.Errorf("invalid idle project timeout %q", value)
	}
	return time.Duration(minutes) * time.Minute, nil
}

type timeoutBody struct {
	Minutes int `json:"minutes"`
}

func (m *Module) settings() httpx.SettingRoute[timeoutBody] {
	return httpx.SettingRoute[timeoutBody]{
		Name: "idle project timeout",
		Get: func(ctx context.Context) (any, error) {
			timeout, err := m.timeout(ctx)
			return map[string]int64{"minutes": int64(timeout / time.Minute)}, err
		},
		Validate: func(req *timeoutBody) error {
			if req.Minutes < 0 || req.Minutes > 43200 {
				return errors.New("minutes must be between 0 (Never) and 43200")
			}
			return nil
		},
		Set: func(ctx context.Context, req timeoutBody) error {
			if err := m.deps.Store.SetSetting(ctx, setting, strconv.Itoa(req.Minutes)); err != nil {
				return err
			}
			m.wakeNow() // A freshly enabled or shortened timeout must not wait out a stretched tick.
			return nil
		},
		MaxBody: 1024,
		Reread:  true,
	}
}

// sweep returns whether any session was found under a managed root (or any
// grace timer is running): the signal for whether the next tick must stay fast.
func (m *Module) sweep(ctx context.Context, now time.Time) (bool, error) {
	timeout, err := m.timeout(ctx)
	if err != nil || timeout == 0 {
		clear(m.idle)
		return err != nil, err
	}
	next := map[state.Key]observation{}
	defer func() { m.idle = next }()
	type candidate struct {
		target Target
		key    state.Key
		stamp  string
		keys   []state.Key
	}
	var eligible []candidate
	var queueKeys []state.Key
	candidates := false
	for _, target := range m.deps.Targets() {
		roots, err := target.Runtime.ManagedIdleProjects(ctx)
		if err != nil {
			return true, err
		}
		if len(roots) == 0 {
			continue
		}
		inventory, err := projectInventory(ctx, m, target, false)
		if err != nil {
			candidates = true // An uncertain read must retry on the base cadence.
			log.WithError(err).Warn("idle projects: reading inventory")
			continue // Reset every affected timer after an uncertain inventory.
		}
		for _, root := range roots {
			if len(inventory.sessions[root]) != 0 {
				candidates = true
			}
			key := state.Key{Platform: string(target.Platform.ID()), SessionID: root}
			sessions, stamp, idle, err := m.eligibleInventory(ctx, target, root, false, inventory)
			if err != nil {
				candidates = true
				log.WithError(err).WithField("project", root).Warn("idle projects: checking eligibility")
				continue // An uncertain read resets the grace period.
			}
			if !idle {
				continue
			}
			start := len(queueKeys)
			queueKeys = appendQueueKeys(queueKeys, key.Platform, sessions)
			eligible = append(eligible, candidate{target, key, stamp, queueKeys[start:]})
		}
	}
	queued, err := m.deps.Store.QueuedMessageCounts(ctx, queueKeys)
	if err != nil {
		return true, err // Queue state is uncertain; reset grace timers.
	}
	for _, c := range eligible {
		if hasQueued(queued, c.keys) {
			continue
		}
		observed := m.idle[c.key]
		if observed.since.IsZero() || observed.stamp != c.stamp {
			observed = observation{since: now, stamp: c.stamp}
		}
		if now.Sub(observed.since) < timeout {
			next[c.key] = observed
			continue
		}
		root := c.key.SessionID
		stopped, err := c.target.Runtime.CullIdleProject(ctx, root, func(ctx context.Context) (bool, error) {
			_, current, idle, err := m.eligible(ctx, c.target, root, true)
			return idle && current == c.stamp, err
		})
		if err != nil {
			log.WithError(err).WithField("project", root).Warn("idle projects: stopping instance")
		}
		if stopped {
			log.WithFields(log.Fields{"project": root, "platform": c.key.Platform}).Info("idle projects: stopped instance")
		}
	}
	return candidates, nil
}

func appendQueueKeys(keys []state.Key, platform string, sessions []db.Session) []state.Key {
	for _, session := range sessions {
		keys = append(keys, state.Key{Platform: platform, SessionID: session.ID})
	}
	return keys
}

func hasQueued(queued map[state.Key]int, keys []state.Key) bool {
	for _, key := range keys {
		if queued[key] != 0 {
			return true
		}
	}
	return false
}

func active(status db.SessionStatus) bool {
	return status == db.StatusBusy || status == db.StatusWaiting || status == db.StatusLimited
}

func (m *Module) eligible(ctx context.Context, target Target, root string, fresh bool) ([]db.Session, string, bool, error) {
	inventory, err := projectInventory(ctx, m, target, fresh)
	if err != nil {
		return nil, "", false, err
	}
	sessions, stamp, idle, err := m.eligibleInventory(ctx, target, root, fresh, inventory)
	if err != nil || !idle {
		return nil, "", false, err
	}
	// Recheck under the stop callback. Never reuse the sweep's queue snapshot.
	keys := appendQueueKeys(nil, string(target.Platform.ID()), sessions)
	queued, err := m.deps.Store.QueuedMessageCounts(ctx, keys)
	if err != nil || hasQueued(queued, keys) {
		return nil, "", false, err
	}
	return sessions, stamp, true, nil
}

func (m *Module) eligibleInventory(ctx context.Context, target Target, root string, fresh bool, inventory inventory) ([]db.Session, string, bool, error) {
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
	archives, err := m.deps.Store.ArchivedSessions(ctx)
	if err != nil {
		return nil, "", false, err
	}
	overlayKeys := make([]state.Key, 0, len(sessions))
	for _, session := range sessions {
		overlayKeys = append(overlayKeys, state.Key{Platform: string(platform.ID()), SessionID: session.ID})
	}
	routines, err := m.deps.Store.RoutineSessionsFor(ctx, overlayKeys)
	if err != nil {
		return nil, "", false, err
	}
	factory, err := m.deps.Store.FactorySessionsFor(ctx, overlayKeys)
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
		stamps = append(stamps, fmt.Sprintf("%s:%d:%d", session.ID, session.TimeUpdated, archived))
	}
	slices.Sort(stamps)
	return sessions, strings.Join(stamps, ";"), len(sessions) != 0, nil
}

func (m *Module) backgroundWork(ctx context.Context, root string, resolve func(string) (string, error)) (bool, error) {
	runs, err := m.deps.Store.ListRunningRoutineRuns(ctx)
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
	attempts, err := m.deps.Store.ListFactoryAttempts(ctx, "")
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
