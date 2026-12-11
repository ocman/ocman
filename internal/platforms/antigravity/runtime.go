package antigravity

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/ocman/ocman/internal/hostsvc"
	"github.com/ocman/ocman/internal/hostsvc/local"
	"github.com/ocman/ocman/internal/ocruntime"
	"github.com/ocman/ocman/internal/platforms"
	acpexec "github.com/ocman/ocman/internal/platforms/acp"
	"github.com/ocman/ocman/internal/platforms/antigravity/history"
	"github.com/ocman/ocman/internal/platforms/provider"
	"github.com/ocman/ocman/internal/providerprotocol"
	"github.com/ocman/ocman/internal/state"
	"github.com/ocman/ocman/internal/tmux"
	log "github.com/sirupsen/logrus"
)

// supervisorIdentity is part of the launch identity: a supervisor launched
// with another CLI or an older backend is drained and replaced. Bump it when
// the backend protocol or launch arguments change incompatibly.
const supervisorIdentity = "2"

type Config struct {
	Root, DataDir, Version string
	State                  *state.DB
}

type runtime struct {
	ctx                 context.Context
	stop                context.CancelFunc
	manager             *local.ProviderManager
	state               *state.DB
	root, cli, stateDir string
	// standalone is the configured standalone path, cleaned but not
	// symlink-resolved, so it stays stable when a link's target changes.
	standalone string
	rules      *provider.Rules
	// ensureSem serializes Ensure; unlike a mutex, waiting honors the
	// caller's context while a recovery drains an old supervisor.
	ensureSem        chan struct{}
	mu               sync.Mutex
	historyState     platforms.HistoryStateStore
	wg               sync.WaitGroup
	adapter          *provider.Adapter
	endpoint         string
	draining, closed bool
	watch            context.Context
	unwatch          context.CancelFunc
	handler          func(providerprotocol.Event)
	sink             platforms.SessionEventSink
}

// newACPHistoryReader builds the ACP history reader for external sessions.
// Tests replace it so unit tests never launch a real agy binary.
var newACPHistoryReader = func(cli, standaloneRoot, version string) *acpexec.HistoryReader {
	if cli == "" || !filepath.IsAbs(standaloneRoot) {
		return nil
	}
	clean := filepath.Clean(standaloneRoot)
	return acpexec.NewHistoryReader(acpexec.HistoryConfig{
		PlatformID: ID,
		SourceKey:  clean,
		Name:       "Antigravity",
		Options: acpexec.Options{
			Command: acpexec.Command{
				Executable: cli,
				Args:       []string{"acp", "--gemini-dir", filepath.Dir(clean), "--app-data-dir", filepath.Base(clean)},
			},
			Version: version,
		},
	})
}

func NewManaged(ctx context.Context, cfg Config) (*Platform, error) {
	if cfg.State == nil || !filepath.IsAbs(cfg.DataDir) {
		return nil, errors.New("owner state and an absolute Ocman data directory are required for Antigravity")
	}
	p, err := New(cfg.Root)
	if err != nil {
		return nil, err
	}
	stateDir := filepath.Join(cfg.DataDir, "antigravity")
	native := filepath.Join(stateDir, "native", "antigravity-cli")
	if err := os.MkdirAll(native, 0o700); err != nil {
		return nil, fmt.Errorf("preparing private Antigravity runtime: %w", err)
	}
	dataRoot, err := filepath.EvalSymlinks(cfg.DataDir)
	if err != nil {
		return nil, err
	}
	privateRoot, err := filepath.EvalSymlinks(native)
	if err != nil {
		return nil, err
	}
	if privateRoot != filepath.Join(dataRoot, "antigravity", "native", "antigravity-cli") {
		return nil, errors.New("private Antigravity runtime must not use a symlink")
	}
	p.owned, err = antigravityhistory.NewIndex(native)
	if err != nil {
		return nil, err
	}
	source, err := p.owned.HistoryIdentity(ctx)
	if err != nil {
		return nil, err
	}
	binary, err := os.Executable()
	if err != nil {
		return nil, err
	}
	cli := "agy"
	resolvedCLI := ""
	if path, err := exec.LookPath(cli); err == nil {
		cli = path
		resolvedCLI = path
	}
	if newACPHistoryReader != nil && resolvedCLI != "" {
		externalID, err := p.external.HistoryIdentity(ctx)
		if err != nil {
			return nil, err
		}
		p.acpExternal = newACPHistoryReader(resolvedCLI, externalID.SourceKey, cfg.Version)
	}
	rules, err := provider.OpenRules(filepath.Join(stateDir, "rules.json"))
	if err != nil {
		return nil, fmt.Errorf("opening Antigravity permission rules: %w", err)
	}
	ctx, cancel := context.WithCancel(ctx)
	r := &runtime{ctx: ctx, stop: cancel, state: cfg.State, root: source.SourceKey, cli: cli, stateDir: stateDir,
		standalone: filepath.Clean(cfg.Root), rules: rules, ensureSem: make(chan struct{}, 1)}
	backend := ocruntime.NewBackendRuntime(ID, binary, filepath.Join(cfg.DataDir, "p"))
	backend.Args = func() []string {
		return []string{"--agy", cli, "--agy-root", source.SourceKey,
			"--agy-state", stateDir}
	}
	backend.Identity = func() string { return strings.Join([]string{cli, source.SourceKey, supervisorIdentity}, "\x00") }
	r.manager = &local.ProviderManager{Runtime: backend, State: cfg.State, CanonicalRoots: true, OnDrain: func(_, endpoint string, compatible bool) {
		if _, err := r.attach(r.ctx, endpoint, true, compatible); err != nil {
			log.WithError(err).Warn("attaching draining Antigravity supervisor")
		}
	}}
	p.runtime = r
	r.wg.Go(func() {
		if r.lockEnsure(ctx) != nil {
			return
		}
		defer r.unlockEnsure()
		result, found, err := r.manager.Recover(ctx, r.root)
		if err == nil && found {
			_, err = r.attach(ctx, result.Endpoint, false, true)
		}
		if err != nil && ctx.Err() == nil {
			log.WithError(err).Warn("recovering Antigravity supervisor")
		}
	})
	return p, nil
}

func (p *Platform) RuntimeAvailable() bool {
	if p.runtime == nil {
		return false
	}
	_, err := exec.LookPath(p.runtime.cli)
	return err == nil && tmux.IsAvailable()
}

func (r *runtime) attach(ctx context.Context, endpoint string, draining, compatible bool) (*provider.Adapter, error) {
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return nil, context.Canceled
	}
	if r.adapter != nil && endpoint == r.endpoint && r.draining == draining {
		a := r.adapter
		r.mu.Unlock()
		return a, nil
	}
	r.mu.Unlock()
	connect := provider.New
	if !compatible {
		connect = provider.NewDraining
	}
	// Dial without the state lock: /hello may take seconds.
	a, err := connect(ctx, strings.TrimPrefix(endpoint, "unix://"))
	if err != nil {
		return nil, err
	}
	if a.ID() != ID {
		a.Close()
		return nil, fmt.Errorf("unexpected provider at Antigravity supervisor socket")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	switch {
	case r.closed:
		a.Close()
		return nil, context.Canceled
	case r.adapter != nil && endpoint == r.endpoint && r.draining == draining: // a concurrent attach won
		a.Close()
		return r.adapter, nil
	}
	if r.unwatch != nil {
		r.unwatch()
	}
	if r.adapter != nil {
		r.adapter.Close()
	}
	r.adapter, r.endpoint, r.draining, r.unwatch = a, endpoint, draining, nil
	a.SetEventHandler(r.handler)
	a.SetSessionEventSink(r.sink)
	a.SetRules(r.rules)
	r.watchLocked()
	return a, nil
}

func (r *runtime) watchLocked() {
	if r.watch == nil || r.adapter == nil || r.unwatch != nil {
		return
	}
	ctx, cancel := context.WithCancel(r.watch)
	a := r.adapter
	r.unwatch = cancel
	r.wg.Go(func() {
		if err := a.WatchEvents(ctx); err != nil && ctx.Err() == nil {
			log.WithError(err).Warn("Antigravity supervisor event stream ended")
		}
	})
}

func (p *Platform) EnsureRuntime(ctx context.Context, dir string) (*hostsvc.EnsureRuntimeResult, error) {
	if p.runtime == nil {
		return nil, platforms.ErrUnsupported
	}
	if !filepath.IsAbs(dir) {
		return nil, errors.New("an absolute working directory is required for Antigravity")
	}
	result, _, err := p.runtime.ensure(ctx)
	if err != nil {
		return nil, err
	}
	out := *result
	out.RepoRoot = dir
	return &out, nil
}

func (r *runtime) ensure(ctx context.Context) (*hostsvc.EnsureRuntimeResult, *provider.Adapter, error) {
	if err := r.lockEnsure(ctx); err != nil {
		return nil, nil, err
	}
	defer r.unlockEnsure()
	return r.ensureLocked(ctx)
}

func (r *runtime) ensureLocked(ctx context.Context) (*hostsvc.EnsureRuntimeResult, *provider.Adapter, error) {
	result, err := r.manager.Ensure(ctx, r.root)
	if err != nil {
		return nil, nil, err
	}
	a, err := r.attach(ctx, result.Endpoint, false, true)
	return result, a, err
}

func (r *runtime) lockEnsure(ctx context.Context) error {
	select {
	case r.ensureSem <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-r.ctx.Done():
		return r.ctx.Err()
	}
}

func (r *runtime) unlockEnsure() { <-r.ensureSem }

func (p *Platform) current() *provider.Adapter {
	if p.runtime == nil {
		return nil
	}
	p.runtime.mu.Lock()
	defer p.runtime.mu.Unlock()
	return p.runtime.adapter
}

// serving is the adapter for runtime status reads. A draining supervisor
// only answers prompt replies, aborts and events, so reads use history.
func (p *Platform) serving() *provider.Adapter {
	if p.runtime == nil {
		return nil
	}
	p.runtime.mu.Lock()
	defer p.runtime.mu.Unlock()
	if p.runtime.draining {
		return nil
	}
	return p.runtime.adapter
}

func (p *Platform) execute(ctx context.Context, fn func(*provider.Adapter) error) error {
	if p.runtime == nil {
		return platforms.ErrUnsupported
	}
	r := p.runtime
	select {
	case r.ensureSem <- struct{}{}:
	default:
		// While an ensure drains the old supervisor it accepts no new
		// turns. A drain that was interrupted holds no lock; the ensure
		// below retries the replacement.
		r.mu.Lock()
		draining := r.draining
		r.mu.Unlock()
		if draining {
			return platforms.ErrBusy
		}
		if err := r.lockEnsure(ctx); err != nil {
			return err
		}
	}
	// Probe before sending; never retry an uncertain create or prompt.
	_, a, err := r.ensureLocked(ctx)
	r.unlockEnsure()
	if err != nil {
		return err
	}
	return fn(a)
}

func (p *Platform) Close() {
	p.closeRuntime()
	// History reads may still run after Close; they only stop caching copies.
	_ = p.external.Close()
	if p.acpExternal != nil {
		_ = p.acpExternal.Close()
	}
	if p.owned != nil {
		_ = p.owned.Close()
	}
}

func (p *Platform) closeRuntime() {
	r := p.runtime
	if r == nil {
		return
	}
	r.mu.Lock()
	first := !r.closed
	r.closed = true
	if r.unwatch != nil {
		r.unwatch()
	}
	a := r.adapter
	r.adapter = nil
	r.mu.Unlock()
	r.stop()
	if first {
		r.joinEnsure()
	}
	if a != nil {
		a.Close()
	}
	r.wg.Wait()
}

// closeJoinTimeout covers a supervisor handoff's registration and rollback.
const closeJoinTimeout = 25 * time.Second

// joinEnsure waits for a running ensure, which may still be recording a
// launched supervisor in owner state, and keeps the lock so none starts.
func (r *runtime) joinEnsure() {
	timer := time.NewTimer(closeJoinTimeout)
	defer timer.Stop()
	select {
	case r.ensureSem <- struct{}{}:
	case <-timer.C:
		log.Warn("closing Antigravity while a supervisor handoff is still running")
	}
}

func (p *Platform) SetEventHandler(fn func(providerprotocol.Event)) {
	if r := p.runtime; r != nil {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.handler = fn
		if r.adapter != nil {
			r.adapter.SetEventHandler(fn)
		}
	}
}

func (p *Platform) SetSessionEventSink(sink platforms.SessionEventSink) {
	if r := p.runtime; r != nil {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.sink = sink
		if r.adapter != nil {
			r.adapter.SetSessionEventSink(sink)
		}
	}
}

func (p *Platform) WatchEvents(ctx context.Context) error {
	r := p.runtime
	if r == nil {
		return platforms.ErrUnsupported
	}
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return context.Canceled
	}
	r.watch = ctx
	r.watchLocked()
	r.mu.Unlock()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-r.ctx.Done():
		return r.ctx.Err()
	}
}
