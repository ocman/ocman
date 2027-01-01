package local

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	gitpkg "github.com/ocman/ocman/internal/git"
	"github.com/ocman/ocman/internal/hostsvc"
	"github.com/ocman/ocman/internal/ocruntime"
	"github.com/ocman/ocman/internal/providerprotocol"
	"github.com/ocman/ocman/internal/state"
	log "github.com/sirupsen/logrus"
)

// ProviderManager is wired into hostsvc/local.Deps.Runtimes by provider
// registration. Persisted rows are always probed, including the first ensure
// after a dashboard restart. Replacement returns a new endpoint; the caller
// must create a fresh provider adapter rather than carrying over its cursor.
type ProviderManager struct {
	Runtime *ocruntime.BackendRuntime
	State   ProviderState
	// OnDrain is called before a supervisor is drained for replacement,
	// with whether it still speaks a supported protocol, so the dashboard
	// keeps a route that answers its pending prompts until it settles.
	OnDrain func(root, endpoint string, compatible bool)
	// CanonicalRoots is for owner-allocated runtime roots, not project paths.
	// They must not collapse to a surrounding repository's main checkout or
	// follow aliases introduced after the owning integration prepared them.
	CanonicalRoots bool
	// StaleRetry is how often UntilCurrent tries again; zero means 30 seconds.
	StaleRetry time.Duration
	mu         sync.Mutex
	roots      map[string]*sync.Mutex
}

func (m *ProviderManager) Ensure(ctx context.Context, directory string) (*hostsvc.EnsureRuntimeResult, error) {
	var root string
	var err error
	if m.CanonicalRoots {
		root, err = strictRuntimeRoot(directory)
	} else {
		root, err = ProviderRoot(ctx, directory)
	}
	if err != nil {
		return nil, err
	}
	return m.ensureRoot(ctx, root)
}

// ProviderRoot keys a directory's supervisor: the main checkout, so every
// linked worktree shares it, or the canonical directory outside a repository
// (Claude sessions need no repository).
func ProviderRoot(ctx context.Context, directory string) (string, error) {
	if root, err := gitpkg.ResolveMainRepoRoot(ctx, directory); err == nil {
		return root, nil
	}
	return CanonicalProviderRoot(directory)
}

// CanonicalProviderRoot resolves an explicit runtime directory without treating
// it as a project. Named machine supervisors use it for account-scoped keys.
func CanonicalProviderRoot(directory string) (string, error) {
	if !filepath.IsAbs(directory) {
		return "", fmt.Errorf("provider directory must be absolute: %q", directory)
	}
	root, err := filepath.EvalSymlinks(directory)
	if err != nil {
		return "", err
	}
	if info, err := os.Stat(root); err != nil || !info.IsDir() {
		return "", fmt.Errorf("provider directory %q is not a directory", directory)
	}
	return root, nil
}

func strictRuntimeRoot(directory string) (string, error) {
	root, err := CanonicalProviderRoot(directory)
	if err == nil && root != filepath.Clean(directory) {
		return "", fmt.Errorf("provider runtime directory no longer matches its canonical root")
	}
	return root, err
}

// UntilCurrent runs recover, which recovers root's supervisor and attaches to
// it, and repeats it while that supervisor is from an earlier ocman build or is
// running but not yet answering. A busy one is kept at startup, and nothing
// else may ever ensure its root.
func (m *ProviderManager) UntilCurrent(ctx context.Context, root string, recover func() (*hostsvc.EnsureRuntimeResult, bool, error)) error {
	every := m.StaleRetry
	if every == 0 {
		every = 30 * time.Second
	}
	for {
		res, ok, err := recover()
		if err != nil {
			return err
		}
		if ok && !m.Runtime.Stale(&res.Runtime) || !ok && !m.running(ctx, root) {
			return nil
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(every):
		}
	}
}

// running reports a tracked supervisor whose process has not ended.
func (m *ProviderManager) running(ctx context.Context, root string) bool {
	row, exists, err := m.State.GetManagedProvider(ctx, m.Runtime.PlatformID, root)
	if err != nil || !exists {
		return false
	}
	alive, err := m.Runtime.Alive(ctx, &ocruntime.Instance{Kind: row.Kind, ID: row.RuntimeID})
	return err != nil || alive
}

// Recover reattaches a persisted supervisor after a dashboard restart
// without launching one: a healthy row is reused, an out-of-range one is
// drained and replaced (AD-5), and a dead one is left for the next Ensure.
func (m *ProviderManager) Recover(ctx context.Context, root string) (*hostsvc.EnsureRuntimeResult, bool, error) {
	if m.Runtime == nil || m.State == nil {
		return nil, false, fmt.Errorf("provider manager requires runtime and state")
	}
	if m.CanonicalRoots {
		if _, err := strictRuntimeRoot(root); err != nil {
			return nil, false, err
		}
	}
	row, exists, err := m.State.GetManagedProvider(ctx, m.Runtime.PlatformID, root)
	if err != nil || !exists {
		return nil, false, err
	}
	inst := &ocruntime.Instance{Endpoint: row.Endpoint, Kind: row.Kind, ID: row.RuntimeID, PID: row.PID, RepoRoot: root}
	err = m.Runtime.Probe(ctx, inst)
	if err == nil && m.Runtime.Current(inst) && !m.Runtime.Stale(inst) {
		return &hostsvc.EnsureRuntimeResult{Endpoint: inst.Endpoint, RepoRoot: root, Runtime: *inst}, true, nil
	}
	var skew *providerprotocol.VersionError
	if err != nil && !errors.As(err, &skew) {
		return nil, false, nil
	}
	result, err := m.ensureRoot(ctx, root)
	return result, err == nil, err
}

func (m *ProviderManager) ensureRoot(ctx context.Context, root string) (*hostsvc.EnsureRuntimeResult, error) {
	if m.Runtime == nil || m.State == nil {
		return nil, fmt.Errorf("provider manager requires runtime and state")
	}
	unlock := m.lockRoot(root)
	defer unlock()
	r := m.Runtime
	row, exists, err := m.State.GetManagedProvider(ctx, r.PlatformID, root)
	if err != nil {
		return nil, err
	}
	if exists {
		inst := &ocruntime.Instance{Endpoint: row.Endpoint, Kind: row.Kind, ID: row.RuntimeID, PID: row.PID, RepoRoot: root}
		err = r.Probe(ctx, inst)
		if err == nil && r.Current(inst) {
			if err := r.ResumeIdleDrain(ctx, inst); err != nil {
				return nil, err
			}
			if !r.Stale(inst) || !m.stopStale(ctx, inst) {
				return &hostsvc.EnsureRuntimeResult{Endpoint: inst.Endpoint, RepoRoot: root, Runtime: *inst}, nil
			}
			if err := m.State.DeleteManagedProvider(ctx, r.PlatformID, root); err != nil {
				return nil, err
			}
			m.discard(ctx, inst)
			return m.launch(ctx, root)
		}
		// An out-of-range protocol or an earlier launch configuration (another
		// CLI or Claude config) is replaced, but only once it has settled.
		var skew *providerprotocol.VersionError
		replace := err == nil || errors.As(err, &skew)
		if replace {
			if m.OnDrain != nil {
				m.OnDrain(root, inst.Endpoint, err == nil)
			}
			// /drain is a version-independent control operation; of an
			// out-of-range supervisor only it and the version-independent
			// prompt and abort routes are used (provider.NewDraining).
			for {
				idle, err := r.Drain(ctx, inst)
				if err != nil {
					return nil, err
				}
				if idle {
					break
				}
				timer := time.NewTimer(time.Second)
				select {
				case <-ctx.Done():
					timer.Stop()
					return nil, ctx.Err()
				case <-timer.C:
				}
			}
			if err := r.Stop(ctx, inst); err != nil {
				return nil, err
			}
		}
		if !replace {
			alive, aliveErr := r.Alive(ctx, inst)
			if aliveErr != nil {
				return nil, aliveErr
			}
			if alive {
				return nil, err
			}
		}
		// Only a confirmed dead handle or a completed drain permits replacement.
		if err := m.State.DeleteManagedProvider(ctx, r.PlatformID, root); err != nil {
			return nil, err
		}
		m.discard(ctx, inst)
	}
	return m.launch(ctx, root)
}

// launch starts and registers a supervisor for root. The caller holds root's
// lock and has removed any earlier row.
func (m *ProviderManager) launch(ctx context.Context, root string) (*hostsvc.EnsureRuntimeResult, error) {
	r := m.Runtime
	inst, err := r.Launch(ctx, ocruntime.LaunchSpec{RepoRoot: root})
	if err != nil {
		return nil, err
	}
	if err := m.register(ctx, root, inst); err != nil {
		return nil, err
	}
	deadline := time.NewTimer(10 * time.Second)
	defer deadline.Stop()
	for {
		if err := r.Probe(ctx, inst); err == nil {
			return &hostsvc.EnsureRuntimeResult{Endpoint: inst.Endpoint, RepoRoot: root, Runtime: *inst, Launched: true}, nil
		}
		timer := time.NewTimer(50 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, ctx.Err()
		case <-deadline.C:
			timer.Stop()
			return nil, fmt.Errorf("provider supervisor did not become ready")
		case <-timer.C:
		}
	}
}

// discard removes a stopped, untracked supervisor's directory. Failing only
// leaves it for the startup sweep.
func (m *ProviderManager) discard(ctx context.Context, inst *ocruntime.Instance) {
	if err := m.Runtime.Discard(ctx, inst); err != nil {
		log.WithError(err).WithFields(log.Fields{"platform": m.Runtime.PlatformID, "runtime_id": inst.ID}).
			Debug("keeping a stopped supervisor's directory")
	}
}

// Budgets for the launch handoff, each independent of the caller: an
// untracked supervisor would keep running and hold its binding lock.
const (
	providerRegisterTimeout = 10 * time.Second
	providerRollbackTimeout = 10 * time.Second
)

// register persists a launched supervisor before readiness, so a timeout or
// restart still finds and probes it rather than creating another one. If it
// cannot be recorded it is stopped, with a budget of its own.
func (m *ProviderManager) register(ctx context.Context, root string, inst *ocruntime.Instance) error {
	persist, cancel := context.WithTimeout(context.WithoutCancel(ctx), providerRegisterTimeout)
	defer cancel()
	err := m.State.UpsertManagedProvider(persist, m.Runtime.PlatformID, root, state.ManagedInstance{Endpoint: inst.Endpoint, Kind: inst.Kind, RuntimeID: inst.ID, PID: inst.PID, LaunchedAt: time.Now()})
	if err == nil {
		return nil
	}
	rollback, cancelRollback := context.WithTimeout(context.WithoutCancel(ctx), providerRollbackTimeout)
	defer cancelRollback()
	if stopErr := m.Runtime.Stop(rollback, inst); stopErr != nil {
		log.WithError(stopErr).WithFields(log.Fields{"platform": m.Runtime.PlatformID, "runtime_id": inst.ID}).
			Error("stopping a provider supervisor that could not be recorded")
	}
	return err
}
