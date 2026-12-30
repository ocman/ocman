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

const defaultServiceNoticeEvery = 10 * time.Minute

// serviceCheckEvery paces checks that found no usable service.
var serviceCheckEvery = time.Minute

func isService(inst *ocruntime.Instance) bool {
	return inst != nil && inst.Kind == ocruntime.KindService
}

// OpenCodeUsesSharedService reports the currently tracked runtime without probing it.
func (h *Host) OpenCodeUsesSharedService() bool {
	return isService(h.currentInstance(h.machineRoot()))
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
	if !errors.Is(err, ocv2.ErrNoService) {
		h.publishMachineStopped(false) // a service may serve the same database
	}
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

// noteServiceAlongside warns, at most once per serviceNoticeEvery, when
// OpenCode's background service registered after ocman started its own server
// on the same database: two servers there stall each other. Ocman never stops
// its server for this on its own, because OpenCode cannot refuse new turns and
// a stop could interrupt one; /restart-opencode switches to the service.
// A check that finds no usable service is retried after serviceCheckEvery, so
// a service that becomes ready later is reported promptly.
func (h *Host) noteServiceAlongside(ctx context.Context, root string, inst *ocruntime.Instance) {
	if isService(inst) || h.deps.OpenCodeService == nil || root != h.machineRoot() {
		return
	}
	now := time.Now()
	h.mu.Lock()
	due := !now.Before(h.serviceNoticeAt)
	if due {
		h.serviceNoticeAt = now.Add(serviceCheckEvery)
	}
	h.mu.Unlock()
	if !due {
		return
	}
	svc, err := h.deps.OpenCodeService()
	if err != nil {
		return
	}
	if err := h.runtime.Probe(ctx, &ocruntime.Instance{Endpoint: svc.URL, Kind: ocruntime.KindService, PID: svc.PID}); err != nil {
		return
	}
	h.mu.Lock()
	h.serviceNoticeAt = now.Add(h.serviceNoticeEvery)
	h.mu.Unlock()
	log.WithFields(log.Fields{"directory": root, "endpoint": inst.Endpoint, "service": svc.URL}).
		Warn("host: OpenCode's background service runs next to ocman's OpenCode server on the same database, which slows both; run /restart-opencode in a session when it is idle to switch to the service")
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
