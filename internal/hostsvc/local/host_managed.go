package local

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"path/filepath"
	"syscall"
	"time"

	"github.com/ocman/ocman/internal/hostsvc"
	"github.com/ocman/ocman/internal/ocruntime"
	"github.com/ocman/ocman/internal/platforms/opencode/api"
	log "github.com/sirupsen/logrus"
)

// EnsureProjectOpencode ensures the machine's OpenCode server, which serves
// every project.
func (h *Host) EnsureProjectOpencode(ctx context.Context, req hostsvc.EnsureProjectOpencodeRequest) (*hostsvc.EnsureRuntimeResult, error) {
	if !h.opencodeEnabled() {
		return nil, fmt.Errorf("OpenCode is disabled")
	}
	return h.ensureMachine(ctx, req.ProjectDir, h.ensureLocked, "ensure")
}

const sfLaunchTimeout = 2 * time.Minute

// errHostFinalized refuses detached work once the host is shutting down.
var errHostFinalized = errors.New("host is shutting down")

// The shared launch outlives any one caller, bounded by sfLaunchTimeout
// and ended by Finalize, which joins it.
func (h *Host) sfDoDetached(ctx context.Context, repoRoot string, fn func(context.Context, string) (*hostsvc.EnsureRuntimeResult, error), operation string) (*hostsvc.EnsureRuntimeResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	type sfResult struct {
		v   any
		err error
	}
	done := make(chan sfResult, 1)
	detached, finish, ok := h.startDetached(ctx, sfLaunchTimeout)
	if !ok {
		return nil, errHostFinalized
	}
	go func() {
		defer finish()
		key := operation + "\x00" + repoRoot
		h.observeFlight("join", key)
		ch := h.sf.DoChan(key, func() (any, error) {
			finish := h.beginRuntimeMutation(repoRoot)
			defer finish()
			return fn(detached, repoRoot)
		})
		h.observeFlight("joined", key)
		r := <-ch
		done <- sfResult{r.Val, r.Err}
	}()
	select {
	case r := <-done:
		if r.err != nil {
			return nil, r.err
		}
		return r.v.(*hostsvc.EnsureRuntimeResult), nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func ambiguousProbe(err error) bool {
	var networkError net.Error
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, ocruntime.ErrProbeNotReady) || errors.Is(err, syscall.ECONNRESET) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || (errors.As(err, &networkError) && networkError.Timeout())
}

func (h *Host) beforeReplace(ctx context.Context, root, reason string, inst *ocruntime.Instance) error {
	if h.deps.BeforeReplace != nil {
		if err := h.deps.BeforeReplace(ctx, root, reason); err != nil {
			return err
		}
	}
	log.WithFields(log.Fields{"directory": root, "endpoint": inst.Endpoint, "instance_id": inst.ID, "reason": reason}).Warn("host: restarting managed opencode")
	return nil
}

func (h *Host) ensureLocked(ctx context.Context, repoRoot string) (*hostsvc.EnsureRuntimeResult, error) {
	if err := h.validateReplacementRoot(repoRoot); err != nil {
		return nil, err
	}
	if stopped, err := h.reconcileStopped(ctx, repoRoot, false); err != nil {
		return nil, err
	} else if stopped {
		return h.launchOrUseService(ctx, repoRoot)
	}
	if inst := h.reuseCandidate(ctx, repoRoot); inst != nil {
		// A recovered candidate remains retained until replacement actually stops it.
		h.setInstance(repoRoot, inst)
		probeErr := h.probeRunning(ctx, inst)
		if probeErr == nil {
			h.authorizeInstance(repoRoot, inst)
			h.noteServiceAlongside(ctx, repoRoot, inst)
			return &hostsvc.EnsureRuntimeResult{Endpoint: inst.Endpoint, RepoRoot: repoRoot, Runtime: *inst}, nil
		}
		if isService(inst) {
			// Never stop the shared service: re-read its registration (it
			// may have restarted on another port) or fall back to a launch.
			h.forgetService(repoRoot)
			return h.launchOrUseService(ctx, repoRoot)
		}
		if errors.Is(probeErr, ocruntime.ErrProbeIdentityMismatch) {
			// Retain the local cleanup handle, never authorize the rejected URL.
			h.revokeInstanceAuthorization(repoRoot)
			h.publishMachineServer("")
		}
		// A slow or overloaded API is not proof that its active turns are dead.
		if ambiguousProbe(probeErr) {
			log.WithError(probeErr).WithFields(log.Fields{"directory": repoRoot, "endpoint": inst.Endpoint, "instance_id": inst.ID}).Warn("host: managed opencode probe inconclusive; preserving server")
			return nil, probeErr
		}
		log.WithError(probeErr).WithFields(log.Fields{"directory": repoRoot, "endpoint": inst.Endpoint, "instance_id": inst.ID}).Warn("host: managed opencode probe failed; relaunching")
		if err := h.beforeReplace(ctx, repoRoot, "failed health probe", inst); err != nil {
			return nil, err
		}
		if err := h.stopForReplacement(ctx, repoRoot, inst); err != nil {
			return nil, err
		}
		return h.launchOrUseService(ctx, repoRoot)
	}
	if res, handled, err := h.useService(ctx, repoRoot); handled {
		return res, err
	}
	return h.launchAndTrack(ctx, repoRoot)
}

func (h *Host) restartLocked(ctx context.Context, repoRoot string) (*hostsvc.EnsureRuntimeResult, error) {
	if err := h.validateReplacementRoot(repoRoot); err != nil {
		return nil, err
	}
	if stopped, err := h.reconcileStopped(ctx, repoRoot, true); err != nil {
		return nil, err
	} else if stopped {
		return h.launchOrUseService(ctx, repoRoot)
	}
	if inst := h.reuseCandidate(ctx, repoRoot); inst != nil {
		if isService(inst) {
			return nil, ErrServiceNotManaged
		}
		// Cleanup ownership is not routing authorization. Revalidate even an
		// explicit restart so a durable rejected/recycled URL cannot reappear.
		h.setInstance(repoRoot, inst)
		if probeErr := h.runtime.Probe(ctx, inst); errors.Is(probeErr, ocruntime.ErrProbeIdentityMismatch) {
			h.revokeInstanceAuthorization(repoRoot)
			h.publishMachineServer("")
		} else if probeErr == nil {
			h.authorizeInstance(repoRoot, inst)
		}
		if err := h.beforeReplace(ctx, repoRoot, "requested restart", inst); err != nil {
			return nil, err
		}
		if err := h.stopForReplacement(ctx, repoRoot, inst); err != nil {
			return nil, err
		}
	} else {
		log.WithFields(log.Fields{"directory": repoRoot, "reason": "requested restart", "tracked_instance": false}).Warn("host: restarting managed opencode")
		h.clearInstance(repoRoot)
		if h.store != nil {
			if err := h.store.Delete(ctx, repoRoot); err != nil {
				log.WithError(err).WithField("directory", repoRoot).Warn("host: deleting managed opencode row for restart")
			}
		}
	}
	return h.launchOrUseService(ctx, repoRoot)
}

func (h *Host) launchAndTrack(ctx context.Context, repoRoot string) (*hostsvc.EnsureRuntimeResult, error) {
	if prepare := h.deps.PrepareOpenCodeLaunch; prepare != nil {
		if err := prepare(); err != nil {
			return nil, err
		}
	}
	port, err := ocruntime.AllocateLoopbackPort()
	if err != nil {
		return nil, err
	}
	log.WithFields(log.Fields{"directory": repoRoot, "port": port}).Info("host: launching project opencode")
	inst, err := h.runtime.Launch(ctx, ocruntime.LaunchSpec{
		RepoRoot: repoRoot, Host: "127.0.0.1", Port: port,
		Starting: func() { h.publishMachineStopped(false) },
	})
	if err != nil {
		log.WithError(err).WithField("directory", repoRoot).Error("host: failed to launch project opencode")
		return nil, err
	}
	if probeErr := h.waitForProbe(ctx, inst); probeErr != nil {
		if ambiguousProbe(probeErr) && ctx.Err() == nil {
			// Slow, not dead: a first start after an upgrade migrates the
			// database first. Killing it mid-migration and launching another
			// would leave two servers locking each other out. Keep the handle
			// (unauthorized) so the next ensure probes it again.
			log.WithError(probeErr).WithField("directory", repoRoot).Warn("host: launched opencode is still starting; keeping it")
			h.setInstance(repoRoot, inst)
			h.persistInstance(ctx, repoRoot, inst)
			return nil, probeErr
		}
		log.WithError(probeErr).WithField("directory", repoRoot).Error("host: launched opencode never became healthy; stopping it")
		if err := h.runtime.Stop(context.WithoutCancel(ctx), inst); err != nil {
			log.WithError(err).WithField("directory", repoRoot).Warn("host: stopping unhealthy managed opencode")
		} else {
			h.publishMachineStopped(true)
		}
		h.clearInstance(repoRoot)
		if h.store != nil {
			if err := h.store.Delete(context.WithoutCancel(ctx), repoRoot); err != nil {
				log.WithError(err).WithField("directory", repoRoot).Warn("host: deleting managed opencode row after failed launch")
			}
		}
		return nil, probeErr
	}
	h.authorizeInstance(repoRoot, inst)
	h.persistInstance(ctx, repoRoot, inst)
	return &hostsvc.EnsureRuntimeResult{Endpoint: inst.Endpoint, RepoRoot: repoRoot, Runtime: *inst, Launched: true}, nil
}

func (h *Host) persistInstance(ctx context.Context, repoRoot string, inst *ocruntime.Instance) {
	if h.store == nil {
		return
	}
	mi := ManagedInstance{Endpoint: inst.Endpoint, Kind: inst.Kind, RuntimeID: inst.ID, PID: inst.PID, LaunchedAt: time.Now()}
	if err := h.store.Upsert(ctx, repoRoot, mi); err != nil {
		log.WithError(err).WithField("directory", repoRoot).Warn("host: persisting managed opencode row")
	}
}

func (h *Host) currentInstance(repoRoot string) *ocruntime.Instance {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.instances[repoRoot]
}

func (h *Host) reuseCandidate(ctx context.Context, repoRoot string) *ocruntime.Instance {
	if inst := h.currentInstance(repoRoot); inst != nil {
		return inst
	}
	if h.store == nil {
		return nil
	}
	mi, ok, err := h.store.Get(ctx, repoRoot)
	if err != nil {
		log.WithError(err).WithField("directory", repoRoot).Warn("host: reading persisted managed opencode row")
		return nil
	}
	if !ok {
		return nil
	}
	return &ocruntime.Instance{Endpoint: mi.Endpoint, Kind: mi.Kind, ID: mi.RuntimeID, PID: mi.PID, RepoRoot: repoRoot}
}

func (h *Host) setInstance(repoRoot string, inst *ocruntime.Instance) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.instances[repoRoot] = inst
	h.generations[repoRoot]++
}

func (h *Host) clearInstance(repoRoot string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.instances, repoRoot)
	delete(h.authorized, repoRoot)
	h.generations[repoRoot]++
}

func (h *Host) waitForProbe(ctx context.Context, inst *ocruntime.Instance) error {
	deadline := time.Now().Add(h.portWaitTimeout)
	for {
		err := h.runtime.Probe(ctx, inst)
		if err == nil {
			return nil
		}
		if errors.Is(err, ocapi.ErrAuthentication) {
			return fmt.Errorf("managed OpenCode authentication failed: %w", err)
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("opencode launched for %q but did not become healthy within %s: %w", inst.Endpoint, h.portWaitTimeout, err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(h.portWaitInterval):
		}
	}
}

// runningProbeBudget bounds probeRunning's retries.
var runningProbeBudget = 15 * time.Second

// probeRunning retries an inconclusive probe of an already running server
// within runningProbeBudget. A server stalled on its database answers again
// within seconds; giving up on the first timeout fails session starts.
func (h *Host) probeRunning(ctx context.Context, inst *ocruntime.Instance) error {
	// One deadline bounds the waits and the probe in flight.
	budget, cancel := context.WithTimeout(ctx, runningProbeBudget)
	defer cancel()
	for {
		err := h.runtime.Probe(budget, inst)
		if err == nil || !ambiguousProbe(err) || budget.Err() != nil {
			return err
		}
		select {
		case <-budget.Done():
			return err
		case <-time.After(h.portWaitInterval):
		}
	}
}

func (h *Host) StopProjectOpencode(ctx context.Context, req hostsvc.EnsureProjectOpencodeRequest) error {
	if !h.opencodeEnabled() {
		return nil
	}
	// Only the machine server itself is stopped; a project stop leaves the
	// server shared by every other project running.
	repoRoot := h.machineRoot()
	if filepath.Clean(req.ProjectDir) != repoRoot {
		return nil
	}
	_, err, _ := h.sf.Do("stop\x00"+repoRoot, func() (any, error) {
		finish := h.beginRuntimeMutation(repoRoot)
		defer finish()
		if stopped, err := h.reconcileStopped(ctx, repoRoot, false); stopped || err != nil {
			return nil, err
		}
		if inst := h.reuseCandidate(ctx, repoRoot); isService(inst) {
			// Other OpenCode clients share it: stop routing, not the process.
			h.forgetService(repoRoot)
			return nil, nil
		} else if inst != nil {
			if err := h.runtime.Stop(ctx, inst); err != nil {
				return nil, err
			}
			h.publishMachineStopped(true)
		}
		h.clearInstance(repoRoot)
		h.publishMachineServer("")
		if h.store != nil {
			if err := h.store.Delete(ctx, repoRoot); err != nil {
				return nil, err
			}
		}
		return nil, nil
	})
	return err
}

func (h *Host) RestartProjectOpencode(ctx context.Context, req hostsvc.EnsureProjectOpencodeRequest) (*hostsvc.EnsureRuntimeResult, error) {
	if !h.opencodeEnabled() {
		return nil, fmt.Errorf("OpenCode is disabled")
	}
	return h.confirmedRestart(ctx, req.ProjectDir)
}

func (h *Host) ManagedOpencodes(ctx context.Context) ([]hostsvc.ManagedOpencode, error) {
	if !h.opencodeEnabled() {
		return nil, nil
	}
	if h.store == nil {
		return nil, nil
	}
	instances, err := h.store.List(ctx)
	if err != nil {
		return nil, err
	}
	machine := h.machineRoot()
	if _, ok := instances[machine]; !ok {
		return nil, nil
	}
	return []hostsvc.ManagedOpencode{{RepoRoot: machine, Machine: true}}, nil
}
