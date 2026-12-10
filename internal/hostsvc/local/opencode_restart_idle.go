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

// confirmedRestart runs a confirmed restart. One that joined a declined
// checked restart restarts the server that check kept, bound to it, so a late
// retry never stops a server another restart already switched to.
func (h *Host) confirmedRestart(ctx context.Context, dir string) (*hostsvc.EnsureRuntimeResult, error) {
	res, err := h.ensureMachine(ctx, dir, h.restartLocked, restartFlight)
	for attempt := 1; attempt < restartJoinAttempts; attempt++ {
		var declined *busyRuntimeError
		if !errors.As(err, &declined) {
			return res, err
		}
		expected := declined.inst
		res, err = h.ensureMachine(ctx, dir, func(ctx context.Context, root string) (*hostsvc.EnsureRuntimeResult, error) {
			return h.restartIfCurrent(ctx, root, expected)
		}, restartFlight)
	}
	return res, err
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
	return h.restartLocked(ctx, root)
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

func (e *busyRuntimeError) Unwrap() []error { return []error{hostsvc.ErrRuntimeBusy, e.cause} }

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
// restart already replaced it; then it shares the current runtime.
func (h *Host) restartIfCurrent(ctx context.Context, root string, expected ocruntime.Instance) (*hostsvc.EnsureRuntimeResult, error) {
	if inst := h.reuseCandidate(ctx, root); inst == nil || inst.Endpoint != expected.Endpoint || inst.ID != expected.ID {
		return h.ensureLocked(ctx, root)
	}
	return h.restartLocked(ctx, root)
}
