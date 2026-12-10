package local

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/ocruntime"
	ocv2 "github.com/ocman/ocman/internal/platforms/opencode/apiv2"
)

const ownServerURL = "http://127.0.0.1:7777"

// newOwnServerHost launches ocman's own server while no service is
// registered, then registers the service, as when OpenCode's background
// service starts after ocman.
func newOwnServerHost(t *testing.T) *serviceHost {
	t.Helper()
	s := newServiceHost(t)
	s.setService(nil)
	if res, err := s.ensure(t); err != nil || !res.Launched || res.Endpoint != ownServerURL {
		t.Fatalf("setup launch: res=%+v err=%v", res, err)
	}
	s.setService(&ocv2.Service{URL: serviceURL, PID: 4242, Version: "2.2.7"})
	s.handoverRetry = 0
	return s
}

func (s *serviceHost) setIdle(fn func() (bool, error)) {
	s.rt.pmu.Lock()
	defer s.rt.pmu.Unlock()
	s.rt.idle = func(inst *ocruntime.Instance) (bool, error) {
		if inst.Endpoint != ownServerURL {
			return false, errors.New("idle asked about another server")
		}
		return fn()
	}
}

// Two servers on one database stall each other; a service registered after
// ocman's own launch must take over once ocman's server is idle.
func TestIdleOwnServerHandsOverToLaterService(t *testing.T) {
	s := newOwnServerHost(t)
	s.setIdle(func() (bool, error) { return true, nil })
	res, err := s.ensure(t)
	if err != nil || res.Endpoint != serviceURL || res.Runtime.Kind != ocruntime.KindService {
		t.Fatalf("res=%+v err=%v; want the background service", res, err)
	}
	if s.rt.stopCount() != 1 || s.store.has(machineRoot()) || s.rec.last() != "49374" || s.rt.launchCount() != 1 {
		t.Fatalf("stops=%d persisted=%v published=%q launches=%d; want own server stopped, forgotten and the service routed",
			s.rt.stopCount(), s.store.has(machineRoot()), s.rec.last(), s.rt.launchCount())
	}
}

func TestPersistedOwnServerHandsOverAfterRestart(t *testing.T) {
	s := newOwnServerHost(t)
	s.clearInstance(machineRoot()) // a restarted ocman knows only the persisted row
	s.setIdle(func() (bool, error) { return true, nil })
	if res, err := s.ensure(t); err != nil || res.Endpoint != serviceURL || s.rt.stopCount() != 1 {
		t.Fatalf("res=%+v err=%v stops=%d; want the persisted own server replaced by the service", res, err, s.rt.stopCount())
	}
}

func TestBusyOwnServerIsKeptUntilIdle(t *testing.T) {
	s := newOwnServerHost(t)
	idle := false
	s.setIdle(func() (bool, error) { return idle, nil })
	if res, err := s.ensure(t); err != nil || res.Endpoint != ownServerURL || s.rt.stopCount() != 0 {
		t.Fatalf("res=%+v err=%v stops=%d; want the busy own server kept", res, err, s.rt.stopCount())
	}
	idle = true
	if res, err := s.ensure(t); err != nil || res.Endpoint != serviceURL || s.rt.stopCount() != 1 {
		t.Fatalf("res=%+v err=%v stops=%d; want the handover once idle", res, err, s.rt.stopCount())
	}
}

func TestOwnServerKeptWithoutHandoverEvidence(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(*serviceHost)
	}{
		{"idleness unknown", func(*serviceHost) {}},
		{"idleness read fails", func(s *serviceHost) {
			s.setIdle(func() (bool, error) { return false, errors.New("status unavailable") })
		}},
		{"service unreachable", func(s *serviceHost) {
			s.setIdle(func() (bool, error) { t.Error("idleness read for an unusable service"); return true, nil })
			s.rt.setProbe(serviceURL, ocruntime.ErrProbeUnreachable)
		}},
		{"service busy", func(s *serviceHost) {
			s.setIdle(func() (bool, error) { t.Error("idleness read for an unready service"); return true, nil })
			s.rt.setProbe(serviceURL, context.DeadlineExceeded)
		}},
		{"service gone", func(s *serviceHost) {
			s.setIdle(func() (bool, error) { return true, nil })
			s.setService(nil)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newOwnServerHost(t)
			tc.setup(s)
			res, err := s.ensure(t)
			if err != nil || res.Endpoint != ownServerURL || s.rt.stopCount() != 0 || s.rec.last() != "7777" {
				t.Fatalf("res=%+v err=%v stops=%d published=%q; want the own server kept and routed", res, err, s.rt.stopCount(), s.rec.last())
			}
		})
	}
}

func TestHandoverPreparationFailureKeepsOwnServer(t *testing.T) {
	s := newOwnServerHost(t)
	s.setIdle(func() (bool, error) { return true, nil })
	s.deps.BeforeReplace = func(context.Context, string, string) error { return errors.New("history unavailable") }
	res, err := s.ensure(t)
	if err != nil || res.Endpoint != ownServerURL || s.rt.stopCount() != 0 || s.rec.last() != "7777" {
		t.Fatalf("res=%+v err=%v stops=%d published=%q; want the own server kept", res, err, s.rt.stopCount(), s.rec.last())
	}
}

// OpenCode cannot refuse new turns, so one admitted while the replacement was
// prepared must keep the own server running.
func TestTurnStartedDuringHandoverPreparationKeepsOwnServer(t *testing.T) {
	s := newOwnServerHost(t)
	idle := true
	s.setIdle(func() (bool, error) { return idle, nil })
	s.deps.BeforeReplace = func(context.Context, string, string) error { idle = false; return nil }
	res, err := s.ensure(t)
	if err != nil || res.Endpoint != ownServerURL || s.rt.stopCount() != 0 || s.rec.last() != "7777" {
		t.Fatalf("res=%+v err=%v stops=%d published=%q; want the own server kept for the new turn", res, err, s.rt.stopCount(), s.rec.last())
	}
	idle = true
	if res, err := s.ensure(t); err != nil || res.Endpoint != ownServerURL {
		t.Fatalf("res=%+v err=%v; want the preparation hook to admit another turn", res, err)
	}
	s.deps.BeforeReplace = nil
	idle = true
	if res, err := s.ensure(t); err != nil || res.Endpoint != serviceURL || s.rt.stopCount() != 1 {
		t.Fatalf("res=%+v err=%v stops=%d; want the handover once idle through the stop", res, err, s.rt.stopCount())
	}
}

func TestRuntimeWithoutIdleReaderNeverHandsOver(t *testing.T) {
	h := &Host{runtime: &fakeRuntime{}}
	if idle, err := h.runtimeIdle(t.Context(), &ocruntime.Instance{}); idle || !errors.Is(err, errors.ErrUnsupported) {
		t.Fatalf("idle=%v err=%v; want unsupported", idle, err)
	}
}

// blockingProbeRuntime models a server whose probe never answers.
type blockingProbeRuntime struct{ *endpointRuntime }

func (r blockingProbeRuntime) Probe(ctx context.Context, inst *ocruntime.Instance) error {
	if inst.Endpoint != ownServerURL {
		return r.endpointRuntime.Probe(ctx, inst)
	}
	<-ctx.Done()
	return ctx.Err()
}

func TestRunningProbeBudgetBoundsProbeInFlight(t *testing.T) {
	s := newServiceHost(t)
	s.setService(nil)
	if _, err := s.ensure(t); err != nil {
		t.Fatal(err)
	}
	s.runtime = blockingProbeRuntime{s.rt}
	started := time.Now()
	if _, err := s.ensure(t); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v; want the budget's deadline", err)
	}
	if elapsed := time.Since(started); elapsed > runningProbeBudget+time.Second {
		t.Fatalf("ensure took %s; want the in-flight probe bounded by %s", elapsed, runningProbeBudget)
	}
	if s.rt.launchCount() != 1 || s.rt.stopCount() != 0 {
		t.Fatalf("launches=%d stops=%d; want the stalled server kept", s.rt.launchCount(), s.rt.stopCount())
	}
}

func TestHandoverStopFailureIsReported(t *testing.T) {
	s := newOwnServerHost(t)
	s.setIdle(func() (bool, error) { return true, nil })
	s.rt.stopErr = errors.New("tmux unavailable")
	if res, err := s.ensure(t); !errors.Is(err, s.rt.stopErr) || res != nil {
		t.Fatalf("res=%+v err=%v; want the stop failure", res, err)
	}
	if s.rec.last() == "49374" {
		t.Fatal("service routed while the own server may still run")
	}
}

func TestHandoverAttemptsAreThrottled(t *testing.T) {
	s := newOwnServerHost(t)
	s.handoverRetry = defaultHandoverRetry
	reads := 0
	s.setIdle(func() (bool, error) { reads++; return false, nil })
	for range 3 {
		if _, err := s.ensure(t); err != nil {
			t.Fatal(err)
		}
	}
	if reads != 1 {
		t.Fatalf("idleness reads = %d; want one per retry interval", reads)
	}
}

// A running server stalled on its database answers again within seconds;
// one timed-out probe must not fail the caller's session start.
func TestStalledRunningServerIsAwaited(t *testing.T) {
	s := newServiceHost(t)
	s.setService(nil)
	if _, err := s.ensure(t); err != nil {
		t.Fatal(err)
	}
	s.rt.stall(ownServerURL, 3)
	res, err := s.ensure(t)
	if err != nil || res.Endpoint != ownServerURL || s.rt.launchCount() != 1 || s.rt.stopCount() != 0 {
		t.Fatalf("res=%+v err=%v launches=%d stops=%d; want the same server after its stall", res, err, s.rt.launchCount(), s.rt.stopCount())
	}
}
