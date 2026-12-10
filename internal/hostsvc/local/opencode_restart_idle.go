package local

import (
	"context"
	"fmt"

	"github.com/ocman/ocman/internal/hostsvc"
	"github.com/ocman/ocman/internal/ocruntime"
)

// RestartIdleProjectOpencode restarts like RestartProjectOpencode, but only
// when the outgoing server itself reports no running turns. Browsing status
// can miss turns, so the check reads the runtime inside the restart flight.
func (h *Host) RestartIdleProjectOpencode(ctx context.Context, req hostsvc.EnsureProjectOpencodeRequest) (*hostsvc.EnsureRuntimeResult, error) {
	if !h.opencodeEnabled() {
		return nil, fmt.Errorf("OpenCode is disabled")
	}
	return h.ensureMachine(ctx, req.ProjectDir, h.restartIdleLocked, "restart-idle")
}

func (h *Host) restartIdleLocked(ctx context.Context, root string) (*hostsvc.EnsureRuntimeResult, error) {
	if inst := h.reuseCandidate(ctx, root); inst != nil && !isService(inst) {
		if err := h.requireIdle(ctx, inst); err != nil {
			return nil, err
		}
	}
	return h.restartLocked(ctx, root)
}

// requireIdle accepts a server reporting no turns, or one that definitely
// stopped answering. Unknown activity keeps it.
func (h *Host) requireIdle(ctx context.Context, inst *ocruntime.Instance) error {
	reader, ok := h.runtime.(ocruntime.IdleReader)
	if !ok {
		return hostsvc.ErrRuntimeBusy
	}
	idle, err := reader.Idle(ctx, inst)
	if err == nil && idle {
		return nil
	}
	if err == nil {
		return hostsvc.ErrRuntimeBusy
	}
	if probeErr := h.runtime.Probe(ctx, inst); probeErr != nil && !ambiguousProbe(probeErr) {
		return nil
	}
	return fmt.Errorf("%w: %w", hostsvc.ErrRuntimeBusy, err)
}
