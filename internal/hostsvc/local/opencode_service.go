package local

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/ocman/ocman/internal/hostsvc"
	"github.com/ocman/ocman/internal/ocruntime"
	"github.com/ocman/ocman/internal/platforms/opencode/api"
	"github.com/ocman/ocman/internal/platforms/opencode/apiv2"
	log "github.com/sirupsen/logrus"
)

// ErrServiceNotManaged refuses lifecycle actions on OpenCode's own
// background service, which other OpenCode clients share.
var ErrServiceNotManaged = errors.New("OpenCode's background service is not managed by ocman; restart it from OpenCode")

const defaultHandoverRetry = time.Minute

func isService(inst *ocruntime.Instance) bool {
	return inst != nil && inst.Kind == ocruntime.KindService
}

// useService routes the v2 machine to OpenCode's own background service
// when one is registered, instead of launching a second server on the
// same database (two servers migrating one database lock each other out).
//
// handled is false when there is no usable service and the caller should
// launch its own. Authentication rejection is handled without launching:
// the service still owns the database. A live service whose probe is
// inconclusive (busy, e.g. migrating) is handled: it is tracked unauthorized
// and the probe error returned, so nothing is launched next to it.
func (h *Host) useService(ctx context.Context, root string) (res *hostsvc.EnsureRuntimeResult, handled bool, err error) {
	if h.deps.OpenCodeService == nil || root != h.machineRoot() {
		return nil, false, nil
	}
	svc, err := h.deps.OpenCodeService()
	if err != nil {
		if !errors.Is(err, ocv2.ErrNoService) {
			log.WithError(err).Warn("host: reading OpenCode service registration")
		}
		return nil, false, nil
	}
	// RepoRoot stays empty: the service is rooted wherever the user first
	// ran opencode, so there is no launch directory to verify.
	inst := &ocruntime.Instance{Endpoint: svc.URL, Kind: ocruntime.KindService, PID: svc.PID}
	fields := log.Fields{"endpoint": svc.URL, "pid": svc.PID, "version": svc.Version}
	probeErr := h.runtime.Probe(ctx, inst)
	switch {
	case probeErr == nil:
		h.authorizeInstance(root, inst)
		log.WithFields(fields).Info("host: using OpenCode background service")
		return &hostsvc.EnsureRuntimeResult{Endpoint: inst.Endpoint, RepoRoot: root, Runtime: *inst}, true, nil
	case errors.Is(probeErr, ocapi.ErrAuthentication):
		return nil, true, fmt.Errorf("authenticating OpenCode background service; check configured OpenCode credentials against its service configuration: %w", probeErr)
	case ambiguousProbe(probeErr):
		h.setInstance(root, inst)
		log.WithError(probeErr).WithFields(fields).Warn("host: OpenCode background service is busy; waiting for it")
		return nil, true, fmt.Errorf("OpenCode background service is not ready yet: %w", probeErr)
	default:
		log.WithError(probeErr).WithFields(fields).Warn("host: OpenCode background service unusable; launching ocman's own server")
		return nil, false, nil
	}
}

// serviceHandoverReady reports whether ocman's own healthy server should give
// way to a service registered after it launched: two servers on one database
// stall each other. It never interrupts work: the service must answer and the
// own server must report no active turns. Checks run once per handoverRetry.
func (h *Host) serviceHandoverReady(ctx context.Context, root string, inst *ocruntime.Instance) bool {
	if _, ok := h.runtime.(ocruntime.IdleReader); !ok || isService(inst) || h.deps.OpenCodeService == nil || root != h.machineRoot() {
		return false
	}
	now := time.Now()
	h.mu.Lock()
	due := !now.Before(h.handoverAt)
	if due {
		h.handoverAt = now.Add(h.handoverRetry)
	}
	h.mu.Unlock()
	if !due {
		return false
	}
	svc, err := h.deps.OpenCodeService()
	if err != nil {
		return false
	}
	fields := log.Fields{"repoRoot": root, "endpoint": inst.Endpoint, "service": svc.URL}
	if err := h.runtime.Probe(ctx, &ocruntime.Instance{Endpoint: svc.URL, Kind: ocruntime.KindService, PID: svc.PID}); err != nil {
		log.WithError(err).WithFields(fields).Debug("host: OpenCode background service not ready for handover")
		return false
	}
	idle, err := h.runtimeIdle(ctx, inst)
	if err != nil || !idle {
		log.WithError(err).WithFields(fields).Debug("host: keeping ocman's OpenCode server until it is idle")
		return false
	}
	return true
}

// runtimeIdle fails closed when the runtime cannot report idleness.
func (h *Host) runtimeIdle(ctx context.Context, inst *ocruntime.Instance) (bool, error) {
	reader, ok := h.runtime.(ocruntime.IdleReader)
	if !ok {
		return false, errors.ErrUnsupported
	}
	return reader.Idle(ctx, inst)
}

// handOverToService retires ocman's own server through the replacement path
// and routes to the service. Preparation failures keep the own server.
// OpenCode cannot refuse new turns, so idleness is read again just before the
// stop: preparation can take long enough for a client to start a turn.
func (h *Host) handOverToService(ctx context.Context, root string, inst *ocruntime.Instance) (*hostsvc.EnsureRuntimeResult, error) {
	fields := log.Fields{"repoRoot": root, "endpoint": inst.Endpoint, "instanceID": inst.ID}
	keep := func() (*hostsvc.EnsureRuntimeResult, error) {
		h.authorizeInstance(root, inst)
		return &hostsvc.EnsureRuntimeResult{Endpoint: inst.Endpoint, RepoRoot: root, Runtime: *inst}, nil
	}
	if err := h.beforeReplace(ctx, root, "OpenCode background service registered", inst); err != nil {
		log.WithError(err).WithFields(fields).Warn("host: preparing OpenCode service handover; keeping ocman's server")
		return keep()
	}
	// A prepared attempt is not yet stopping; the next preparation replaces it.
	if idle, err := h.runtimeIdle(ctx, inst); err != nil || !idle {
		log.WithError(err).WithFields(fields).Info("host: a turn started during OpenCode service handover; keeping ocman's server")
		return keep()
	}
	if err := h.stopForReplacement(ctx, root, inst); err != nil {
		return nil, err
	}
	log.WithFields(fields).Info("host: handed ocman's OpenCode server over to the background service")
	return h.launchOrUseService(ctx, root)
}

// launchOrUseService prefers the background service over a launch.
func (h *Host) launchOrUseService(ctx context.Context, root string) (*hostsvc.EnsureRuntimeResult, error) {
	if res, handled, err := h.useService(ctx, root); handled {
		return res, err
	}
	return h.launchAndTrack(ctx, root)
}

// forgetService drops routing to a service without stopping it.
func (h *Host) forgetService(root string) {
	h.clearInstance(root)
	h.runtimeInventoryChanged()
	h.publishMachineServer("")
}
