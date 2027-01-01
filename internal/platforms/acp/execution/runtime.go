// Package acpexecution runs an ACP agent's sessions in an owner-local
// supervisor and implements the execution half of a platforms.Integration.
package acpexecution

import (
	"context"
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
	acpbackend "github.com/ocman/ocman/internal/platforms/acp/backend"
	"github.com/ocman/ocman/internal/platforms/provider"
	"github.com/ocman/ocman/internal/providerprotocol"
	"github.com/ocman/ocman/internal/state"
	"github.com/ocman/ocman/internal/tmux"
	log "github.com/sirupsen/logrus"
)

// Config describes one agent's supervisor on this machine.
type Config struct {
	ID   platforms.ID
	Name string // display name used in messages
	// Identity is part of the launch identity: a supervisor launched with
	// another CLI or an older identity is drained and replaced. Bump it when
	// the backend protocol or launch arguments change incompatibly.
	Identity string
	CLI      string
	Root     string // canonical native data directory
	StateDir string // Ocman's private state for this agent
	DataDir  string // Ocman's data directory
	// Args are the agent's own `ocman provider <id>` flags.
	Args       func(cli string) []string
	Catalog    acpbackend.Catalog
	State      *state.DB
	WaitForMCP bool // server publishes the final listener outcome via SetMCPAddr
	// ClaimDirectory optionally returns the working directory of a session that
	// was started outside Ocman. The user's first message then continues such a
	// session; without it, those sessions are read-only.
	ClaimDirectory func(ctx context.Context, id string) (string, error)
}

// Runtime owns the supervisor. A nil Runtime is a platform without execution:
// its methods report no live state and refuse mutations as unsupported.
type Runtime struct {
	Manager             *local.ProviderManager
	State               *state.DB
	CLI, Root, StateDir string
	Slot                provider.SupervisorSlot

	id      platforms.ID
	name    string
	catalog acpbackend.Catalog
	mcp     *provider.MCPGate
	ctx     context.Context
	stop    context.CancelFunc
	rules   *provider.Rules
	// ensureSem serializes Ensure; unlike a mutex, waiting honors the
	// caller's context while a recovery drains an old supervisor.
	ensureSem chan struct{}

	claimDirectory func(context.Context, string) (string, error)
	claimMu        sync.Mutex
	claims         chan struct{} // closed and replaced after each send, which can claim

	// bindingWarned holds sessions whose unreadable binding was logged,
	// until it reads again, so list refreshes don't repeat the warning.
	bindingMu     sync.Mutex
	bindingWarned map[string]struct{}
}

// maxBindingWarned bounds bindingWarned; past it, warnings may repeat.
const maxBindingWarned = 1024

// New prepares the runtime and recovers a supervisor that is still running.
func New(ctx context.Context, cfg Config) (*Runtime, error) {
	binary, err := os.Executable()
	if err != nil {
		return nil, err
	}
	rules, err := provider.OpenRules(filepath.Join(cfg.StateDir, "rules.json"))
	if err != nil {
		return nil, fmt.Errorf("opening %s permission rules: %w", cfg.Name, err)
	}
	ctx, cancel := context.WithCancel(ctx)
	r := &Runtime{
		ctx: ctx, stop: cancel, State: cfg.State, Root: cfg.Root, CLI: cfg.CLI, StateDir: cfg.StateDir,
		id: cfg.ID, name: cfg.Name, catalog: cfg.Catalog,
		claimDirectory: cfg.ClaimDirectory, claims: make(chan struct{}),
		rules: rules, ensureSem: make(chan struct{}, 1), mcp: new(provider.MCPGate),
		Slot: provider.SupervisorSlot{ExpectedID: cfg.ID, Rules: rules, LogPrefix: cfg.Name},
	}
	r.Slot.Successor = func(ctx context.Context) (*provider.Adapter, error) {
		if err := r.LockEnsure(ctx); err != nil {
			return nil, err
		}
		defer r.UnlockEnsure()
		_, a, err := r.ensureLocked(ctx)
		return a, err
	}
	backend := ocruntime.NewBackendRuntime(string(cfg.ID), binary, filepath.Join(cfg.DataDir, "p"))
	backend.Args = func() []string {
		return append(cfg.Args(cfg.CLI), acpexec.OwnerArgs(r.mcp.Addr(), cfg.DataDir)...)
	}
	backend.Identity = func() string {
		return strings.Join([]string{cfg.CLI, cfg.Root, cfg.Identity, r.mcp.Addr()}, "\x00")
	}
	r.Manager = &local.ProviderManager{Runtime: backend, State: cfg.State, CanonicalRoots: true, OnDrain: func(_, endpoint string, compatible bool) {
		if _, err := r.Attach(r.ctx, endpoint, true, compatible); err != nil {
			log.WithError(err).Warnf("attaching draining %s supervisor", r.name)
		}
	}}
	if cfg.WaitForMCP {
		r.mcp = provider.NewMCPGate()
	}
	r.Slot.Go(func() {
		if r.mcp.Wait(ctx, r.ctx) != nil {
			return
		}
		err := r.Manager.UntilCurrent(r.ctx, r.Root, func() (*hostsvc.EnsureRuntimeResult, bool, error) {
			if err := r.LockEnsure(ctx); err != nil {
				return nil, false, err
			}
			defer r.UnlockEnsure()
			result, found, err := r.Manager.Recover(ctx, r.Root)
			if err == nil && found {
				_, err = r.Attach(ctx, result.Endpoint, false, true)
			}
			return result, found, err
		})
		if err != nil && ctx.Err() == nil {
			log.WithError(err).Warnf("recovering %s supervisor", r.name)
		}
	})
	return r, nil
}

func (r *Runtime) SetMCPAddr(addr string) {
	if r != nil {
		r.mcp.Publish(addr)
	}
}

func (r *Runtime) RuntimeAvailable() bool {
	if r == nil {
		return false
	}
	_, err := exec.LookPath(r.CLI)
	return err == nil && tmux.IsAvailable()
}

func (r *Runtime) Attach(ctx context.Context, endpoint string, draining, compatible bool) (*provider.Adapter, error) {
	return r.Slot.Attach(ctx, endpoint, draining, compatible)
}

func (r *Runtime) EnsureRuntime(ctx context.Context, dir string) (*hostsvc.EnsureRuntimeResult, error) {
	if r == nil {
		return nil, platforms.ErrUnsupported
	}
	if !filepath.IsAbs(dir) {
		return nil, fmt.Errorf("an absolute working directory is required for %s", r.name)
	}
	if err := r.LockEnsure(ctx); err != nil {
		return nil, err
	}
	defer r.UnlockEnsure()
	result, _, err := r.ensureLocked(ctx)
	if err != nil {
		return nil, err
	}
	out := *result
	out.RepoRoot = dir
	return &out, nil
}

func (r *Runtime) ensureLocked(ctx context.Context) (*hostsvc.EnsureRuntimeResult, *provider.Adapter, error) {
	if err := r.mcp.Wait(ctx, r.ctx); err != nil {
		return nil, nil, err
	}
	result, err := r.Manager.Ensure(ctx, r.Root)
	if err != nil {
		return nil, nil, err
	}
	a, err := r.Attach(ctx, result.Endpoint, false, true)
	return result, a, err
}

func (r *Runtime) LockEnsure(ctx context.Context) error {
	select {
	case r.ensureSem <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-r.ctx.Done():
		return r.ctx.Err()
	}
}

func (r *Runtime) UnlockEnsure() { <-r.ensureSem }

func (r *Runtime) slot() *provider.SupervisorSlot {
	if r == nil {
		return nil
	}
	return &r.Slot
}

// Current is the attached supervisor, which may be draining.
func (r *Runtime) Current() *provider.Adapter { return r.slot().Current() }

// Serving is the attached supervisor if it accepts turns.
func (r *Runtime) Serving() *provider.Adapter { return r.slot().Serving() }

// Account reports the sign-in's quota when a running agent offers it over
// ACP. It never starts the supervisor or an agent.
func (r *Runtime) Account(ctx context.Context) (*providerprotocol.Account, error) {
	if a := r.Current(); a != nil {
		return a.Account(ctx)
	}
	return nil, platforms.ErrUnsupported
}

func (r *Runtime) execute(ctx context.Context, fn func(*provider.Adapter) error) error {
	if r == nil {
		return platforms.ErrUnsupported
	}
	select {
	case r.ensureSem <- struct{}{}:
	default:
		// While an ensure drains the old supervisor it accepts no new
		// turns. A drain that was interrupted holds no lock; the ensure
		// below retries the replacement.
		_, _, draining, _ := r.Slot.State()
		if draining {
			return platforms.ErrBusy
		}
		if err := r.LockEnsure(ctx); err != nil {
			return err
		}
	}
	// Probe before sending; never retry an uncertain create or prompt.
	_, a, err := r.ensureLocked(ctx)
	r.UnlockEnsure()
	if err != nil {
		return err
	}
	return fn(a)
}

// Close detaches from the supervisor, which keeps running.
func (r *Runtime) Close() {
	if r == nil {
		return
	}
	a, first := r.Slot.BeginClose()
	r.stop()
	if first {
		r.joinEnsure()
	}
	if a != nil {
		a.Close()
	}
	r.Slot.Wait()
}

// closeJoinTimeout covers a supervisor handoff's registration and rollback.
const closeJoinTimeout = 25 * time.Second

// joinEnsure waits for a running ensure, which may still be recording a
// launched supervisor in owner state, and keeps the lock so none starts.
func (r *Runtime) joinEnsure() {
	timer := time.NewTimer(closeJoinTimeout)
	defer timer.Stop()
	select {
	case r.ensureSem <- struct{}{}:
	case <-timer.C:
		log.Warnf("closing %s while a supervisor handoff is still running", r.name)
	}
}

func (r *Runtime) SetEventHandler(fn func(providerprotocol.Event)) {
	if r != nil {
		r.Slot.SetEventHandler(fn)
	}
}

func (r *Runtime) SetSessionEventSink(sink platforms.SessionEventSink) {
	if r != nil {
		r.Slot.SetSessionEventSink(sink)
	}
}

func (r *Runtime) WatchEvents(ctx context.Context) error {
	if r != nil {
		return r.Slot.WatchEvents(ctx, r.ctx)
	}
	return platforms.ErrUnsupported
}

// ReloadIdle reads supervisor ownership rather than the runtime inventory,
// which is empty while a supervisor is recovering, draining or not attached.
// Any of those may still own a turn or a pending prompt, so they fail closed.
func (r *Runtime) ReloadIdle(ctx context.Context) (bool, error) {
	if r == nil {
		return true, nil
	}
	select {
	case r.ensureSem <- struct{}{}:
	default:
		// A recovery, drain or launch is in progress.
		return false, nil
	}
	defer r.UnlockEnsure()
	// With the gate free, a draining adapter is left from an interrupted
	// replacement. The persisted row names the supervisor that still owns
	// turns: the old one, or a successor launched before the interruption.
	adapter, endpoint, draining, _ := r.Slot.State()
	if adapter != nil && !draining {
		return provider.EndpointReloadIdle(ctx, endpoint, r.id)
	}
	row, exists, err := r.Manager.State.GetManagedProvider(ctx, string(r.id), r.Root)
	if err != nil || !exists {
		return err == nil, err
	}
	a, err := provider.DialPersistedSupervisor(ctx, string(r.id), r.Root, row, r.Manager.Runtime)
	if err != nil || a == nil {
		return err == nil, err
	}
	defer a.Close()
	return provider.SupervisorReloadIdle(ctx, a, r.id)
}

// CachedSessionObservations uses the supervisor's event cache for sidebar
// reads, without starting the agent.
func (r *Runtime) CachedSessionObservations() map[string]platforms.LiveState {
	if a := r.Current(); a != nil {
		return a.CachedSessionObservations()
	}
	return nil
}

func (r *Runtime) CachedSessionAvailable() bool {
	a := r.Current()
	return a != nil && a.CachedSessionAvailable()
}
