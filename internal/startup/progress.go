// Package startup exposes application readiness and progress while databases
// are being migrated or application services are starting.
package startup

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"sync"
	"time"

	log "github.com/sirupsen/logrus"
)

type Snapshot struct {
	State     string `json:"state"`
	Phase     string `json:"phase"`
	Completed int    `json:"completed"`
	Total     int    `json:"total"`
	Elapsed   int64  `json:"elapsedSeconds"`
}

type Progress struct {
	mu     sync.Mutex
	status Snapshot
	// platform is the full ID for logs only; Snapshot is readable without login.
	platform string
	started  time.Time
	logged   time.Time
	entered  time.Time                // when the current phase began
	spent    map[string]time.Duration // total per phase; batched work revisits phases
}

type progressKey struct{}

type reporterKey struct{}

type platformKey struct{}

// WithPlatform adds a platform field to the log lines of phases reported
// through ctx. A platform set by an outer caller wins: it can name the exact
// connection where inner code only knows the platform type.
func WithPlatform(ctx context.Context, platform string) context.Context {
	if platform == "" || ctx.Value(platformKey{}) != nil {
		return ctx
	}
	return context.WithValue(ctx, platformKey{}, platform)
}

// WithReporter also sends phase observations to report, for example to show
// them as background task progress during deferred preparation.
// report must not block or write to databases used by the caller.
func WithReporter(ctx context.Context, report func(string, int, int)) context.Context {
	return context.WithValue(ctx, reporterKey{}, report)
}

func New(ctx context.Context) (context.Context, *Progress) {
	now := time.Now()
	p := &Progress{started: now, entered: now, spent: map[string]time.Duration{},
		status: Snapshot{State: "starting", Phase: "Opening databases"}}
	return context.WithValue(ctx, progressKey{}, p), p
}

// Report is a no-op outside startup. Counts describe this phase, not an
// estimated overall percentage. Never pass paths, session IDs or raw errors.
// Individual reports are logged at debug level: batches repeat the same phases.
// Heartbeat and the final summary keep slow startups visible at info level.
func Report(ctx context.Context, phase string, completed, total int) {
	if report, ok := ctx.Value(reporterKey{}).(func(string, int, int)); ok {
		report(phase, completed, total)
	}
	if p, ok := ctx.Value(progressKey{}).(*Progress); ok {
		p.mu.Lock()
		defer p.mu.Unlock()
		if p.status.State != "starting" {
			return
		}
		platform, _ := ctx.Value(platformKey{}).(string)
		changed := p.status.Phase != phase || p.platform != platform
		p.platform = platform
		if changed {
			p.leavePhaseLocked()
		}
		p.status.Phase, p.status.Completed, p.status.Total = phase, completed, total
		if changed || time.Since(p.logged) >= 2*time.Second || (total > 0 && completed == total) {
			p.logLocked(log.DebugLevel)
		}
	}
}

// PlatformLabel names a platform in a phase. Progress is readable without a
// login, so a remote platform ("r-<machine>:codex") loses its machine ID.
func PlatformLabel(platform string) string {
	if platform == "" {
		return "unattributed"
	}
	if strings.HasPrefix(platform, "r-") {
		if _, base, ok := strings.Cut(platform, ":"); ok {
			return "remote " + base
		}
	}
	return platform
}

func (p *Progress) Snapshot() Snapshot {
	p.mu.Lock()
	defer p.mu.Unlock()
	s := p.status
	s.Elapsed = int64(time.Since(p.started).Seconds())
	return s
}

// MarkReady ends startup progress once the application admits normal traffic.
func MarkReady(ctx context.Context) {
	if p, ok := ctx.Value(progressKey{}).(*Progress); ok {
		p.finish("ready", "Ready")
	}
}

// MarkFailed reports a safe diagnostic phase when the application must stay
// fenced. The caller logs the underlying error separately.
func MarkFailed(ctx context.Context, phase string) {
	if p, ok := ctx.Value(progressKey{}).(*Progress); ok {
		p.finish("failed", phase)
	}
}

func (p *Progress) finish(state, phase string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.leavePhaseLocked()
	p.status = Snapshot{State: state, Phase: phase}
	fields := log.Fields{"phase": phase, "state": state, "elapsed": time.Since(p.started).Round(time.Millisecond).String()}
	if slowest := p.slowestLocked(); slowest != "" {
		fields["slowest_phases"] = slowest
	}
	log.WithFields(fields).Info("startup finished")
}

func (p *Progress) leavePhaseLocked() {
	now := time.Now()
	p.spent[p.status.Phase] += now.Sub(p.entered)
	p.entered = now
}

// slowestLocked names up to three phases that took at least a second in total.
func (p *Progress) slowestLocked() string {
	var phases []string
	for phase, spent := range p.spent {
		if spent >= time.Second {
			phases = append(phases, phase)
		}
	}
	slices.SortFunc(phases, func(a, b string) int {
		return cmp.Or(cmp.Compare(p.spent[b], p.spent[a]), cmp.Compare(a, b))
	})
	phases = phases[:min(len(phases), 3)]
	for i, phase := range phases {
		phases[i] = phase + " (" + p.spent[phase].Round(100*time.Millisecond).String() + ")"
	}
	return strings.Join(phases, ", ")
}

// Heartbeat reports ongoing work even while one expensive SQL statement runs.
func (p *Progress) Heartbeat(ctx context.Context) {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			p.mu.Lock()
			if p.status.State == "starting" {
				p.logLocked(log.InfoLevel)
			}
			p.mu.Unlock()
		}
	}
}

func (p *Progress) logLocked(level log.Level) {
	p.logged = time.Now()
	fields := log.Fields{"phase": p.status.Phase, "completed": p.status.Completed,
		"total": p.status.Total, "elapsed": time.Since(p.started).Round(time.Second).String(),
		"state": p.status.State}
	if p.platform != "" {
		fields["platform"] = p.platform
	}
	log.WithFields(fields).Log(level, "startup progress")
}
