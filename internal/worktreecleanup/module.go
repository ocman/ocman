// Package worktreecleanup removes safe managed checkouts seven days after
// archive and subsequent activity, and on request through the worktrees MCP
// tool. Session history and branches are retained.
package worktreecleanup

import (
	"context"
	"time"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/hostsvc"
	"github.com/ocman/ocman/internal/module"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/state"
	log "github.com/sirupsen/logrus"
)

const (
	retention     = 7 * 24 * time.Hour
	sweepInterval = time.Hour
	// deferredInterval retries a sweep that had to leave this machine's checkouts
	// for later, because of a pending application task or an unfinished import.
	deferredInterval = 5 * time.Minute
)

type Deps struct {
	Store   *state.DB
	Entries func() []platforms.RegistryEntry
	Router  func() *hostsvc.Router
	// Stored reads this machine's sessions. Nil asks the registered adapters,
	// which is how remote owners are always read.
	Stored *StoredSessions
	// Native is shared by every module of one server. Nil keeps a private one.
	Native *NativeSessions
	Ready  func(string) bool
	Now    func() time.Time
	Idle   func(context.Context) error
	// Caller resolves the session calling the worktrees tool. Nil disables the tool.
	Caller func(ctx context.Context, kind, reference string) (*db.Session, error)
}

type Module struct{ d Deps }

func New(d Deps) *Module {
	if d.Native == nil {
		d.Native = &NativeSessions{}
	}
	return &Module{d: d}
}

func (*Module) Name() string         { return "worktreecleanup" }
func (*Module) Routes(module.Router) {}
func (m *Module) now() time.Time {
	if m.d.Now != nil {
		return m.d.Now()
	}
	return time.Now()
}

// Run catches up after restarts and retries skipped checkouts hourly, or sooner
// when only a passing condition held them back. Due
// dates are derived from persisted archive/activity timestamps, not timers.
func (m *Module) Run(ctx context.Context) {
	if m.d.Store == nil {
		return
	}
	const name = "worktree-cleanup"
	defer module.StopSchedule(ctx, name)
	for {
		timer := time.NewTimer(module.AdaptiveScheduled(ctx, name, sweepInterval, m.scheduledSweep))
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}

// scheduledSweep returns the delay until the next sweep.
func (m *Module) scheduledSweep(ctx context.Context) time.Duration {
	deferred, err := m.sweep(ctx)
	if err != nil && ctx.Err() == nil {
		module.ReportError(ctx, err)
		log.WithError(err).Warn("worktree cleanup deferred")
	}
	if deferred {
		return deferredInterval
	}
	return sweepInterval
}
