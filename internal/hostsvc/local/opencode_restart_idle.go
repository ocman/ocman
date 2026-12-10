package local

import (
	"context"
	"errors"
	"fmt"
	"syscall"

	"github.com/ocman/ocman/internal/hostsvc"
	"github.com/ocman/ocman/internal/ocruntime"
)

// restartFlight is the singleflight operation both restart modes share, so
// overlapping restarts of one server stop it once and share the result.
const restartFlight = "restart"

// restartJoinAttempts bounds how often a confirmed restart retries after
// joining checked restarts that declined.
const restartJoinAttempts = 3

// errRestartTargetReplaced reports that the server a confirmed restart was
// bound to is gone and its replacement is not known.
var errRestartTargetReplaced = errors.New("the OpenCode server to restart was already replaced")

// confirmedRestart runs a confirmed restart. One that joined a declined
// checked restart is bound to the server that check kept, for good: a later
// decline about another server means the target was already replaced, so it
// shares that replacement's result instead of stopping the new server.
func (h *Host) confirmedRestart(ctx context.Context, dir string) (*hostsvc.EnsureRuntimeResult, error) {
	res, err := h.ensureMachine(ctx, dir, h.restartRecorded, restartFlight)
	var target *ocruntime.Instance
	for attempt := 1; attempt < restartJoinAttempts; attempt++ {
		var declined *busyRuntimeError
		if !errors.As(err, &declined) {
			return res, err
		}
		if target == nil {
			kept := declined.inst
			target = &kept
		} else if !sameInstance(declined.inst, *target) {
			return h.replacedResult(ctx, dir, *target)
		}
		expected := *target
		res, err = h.ensureMachine(ctx, dir, func(ctx context.Context, root string) (*hostsvc.EnsureRuntimeResult, error) {
			return h.restartIfCurrent(ctx, root, expected)
		}, restartFlight)
	}
	return res, err
}

type replacedRuntime struct {
	from ocruntime.Instance
	res  hostsvc.EnsureRuntimeResult
}

// restartRecorded restarts and records the server it replaced with the
// result, so restarts bound to that server share it.
func (h *Host) restartRecorded(ctx context.Context, root string) (*hostsvc.EnsureRuntimeResult, error) {
	outgoing := h.reuseCandidate(ctx, root)
	res, err := h.restartLocked(ctx, root)
	if err == nil && outgoing != nil {
		h.mu.Lock()
		if h.lastRestart == nil {
			h.lastRestart = map[string]replacedRuntime{}
		}
		h.lastRestart[root] = replacedRuntime{from: *outgoing, res: *res}
		h.mu.Unlock()
	}
	return res, err
}

// replacedResult returns, without changing any runtime, the server that now
// replaces target: the recorded result of the restart that replaced it while
// it is still the routed server, else the currently routed server. A stale
// recorded endpoint is never returned, so it is never republished.
func (h *Host) replacedResult(ctx context.Context, dir string, target ocruntime.Instance) (*hostsvc.EnsureRuntimeResult, error) {
	root := h.machineRoot()
	endpoint := h.authorizedEndpoint(root)
	inst := h.currentInstance(root)
	if endpoint == "" || inst == nil || sameInstance(*inst, target) {
		return nil, errRestartTargetReplaced
	}
	h.mu.Lock()
	recorded, ok := h.lastRestart[root]
	h.mu.Unlock()
	if ok && sameInstance(recorded.from, target) && recorded.res.Endpoint == endpoint {
		return forProject(ctx, dir, &recorded.res), nil
	}
	return forProject(ctx, dir, &hostsvc.EnsureRuntimeResult{Endpoint: endpoint, RepoRoot: root, Runtime: *inst}), nil
}

func sameInstance(a, b ocruntime.Instance) bool { return a.Endpoint == b.Endpoint && a.ID == b.ID }

func (h *Host) observeFlight(stage, key string) {
	if h.flightHook != nil {
		h.flightHook(stage, key)
	}
}

// RestartIdleProjectOpencode restarts like RestartProjectOpencode, but only
// when the outgoing server itself reports no running turns. Browsing status
// can miss turns, so the check reads the runtime inside the restart flight.
// Joining a confirmed restart in flight shares its result.
func (h *Host) RestartIdleProjectOpencode(ctx context.Context, req hostsvc.EnsureProjectOpencodeRequest) (*hostsvc.EnsureRuntimeResult, error) {
	if !h.opencodeEnabled() {
		return nil, fmt.Errorf("OpenCode is disabled")
	}
	return h.ensureMachine(ctx, req.ProjectDir, h.restartIdleLocked, restartFlight)
}

func (h *Host) restartIdleLocked(ctx context.Context, root string) (*hostsvc.EnsureRuntimeResult, error) {
	if inst := h.reuseCandidate(ctx, root); inst != nil && !isService(inst) {
		if err := h.requireIdle(ctx, inst); err != nil {
			return nil, err
		}
	}
	return h.restartRecorded(ctx, root)
}

// busyRuntimeError declines a checked restart and names the server it kept,
// so a confirmed caller that joined it restarts only that server.
type busyRuntimeError struct {
	inst  ocruntime.Instance
	cause error
}

func (e *busyRuntimeError) Error() string {
	if e.cause == nil {
		return hostsvc.ErrRuntimeBusy.Error()
	}
	return hostsvc.ErrRuntimeBusy.Error() + ": " + e.cause.Error()
}

func (e *busyRuntimeError) Unwrap() []error {
	if e.cause == nil {
		return []error{hostsvc.ErrRuntimeBusy}
	}
	return []error{hostsvc.ErrRuntimeBusy, e.cause}
}

// requireIdle accepts a server reporting no turns, or one whose port refuses
// connections. Anything else, including a live server rejecting credentials,
// is unknown activity and keeps it.
func (h *Host) requireIdle(ctx context.Context, inst *ocruntime.Instance) error {
	busy := func(cause error) error { return &busyRuntimeError{inst: *inst, cause: cause} }
	reader, ok := h.runtime.(ocruntime.IdleReader)
	if !ok {
		return busy(errors.ErrUnsupported)
	}
	idle, err := reader.Idle(ctx, inst)
	if err == nil && idle {
		return nil
	}
	if err == nil {
		return busy(nil)
	}
	if probeErr := h.runtime.Probe(ctx, inst); errors.Is(probeErr, syscall.ECONNREFUSED) {
		return nil
	}
	return busy(err)
}

// restartIfCurrent restarts the server a declined check kept, unless another
// restart already replaced it; then it shares that restart's result without
// changing any runtime.
func (h *Host) restartIfCurrent(ctx context.Context, root string, expected ocruntime.Instance) (*hostsvc.EnsureRuntimeResult, error) {
	if inst := h.reuseCandidate(ctx, root); inst == nil || !sameInstance(*inst, expected) {
		return h.replacedResult(ctx, "", expected)
	}
	return h.restartRecorded(ctx, root)
}
