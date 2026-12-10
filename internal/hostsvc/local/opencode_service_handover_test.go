package local

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/hostsvc"
	"github.com/ocman/ocman/internal/ocruntime"
	ocapi "github.com/ocman/ocman/internal/platforms/opencode/api"
	ocv2 "github.com/ocman/ocman/internal/platforms/opencode/apiv2"
	log "github.com/sirupsen/logrus"
	logtest "github.com/sirupsen/logrus/hooks/test"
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
	return s
}

func serviceNotices(hook *logtest.Hook) int {
	n := 0
	for _, entry := range hook.AllEntries() {
		if entry.Level == log.WarnLevel && strings.Contains(entry.Message, "/restart-opencode") {
			n++
		}
	}
	return n
}

// OpenCode cannot refuse new turns, so ocman never stops its own server for a
// later service on its own. It warns, at most once per interval, and keeps it.
func TestLaterServiceIsReportedNotTakenOver(t *testing.T) {
	hook := logtest.NewGlobal()
	t.Cleanup(hook.Reset)
	s := newOwnServerHost(t)
	for range 3 {
		res, err := s.ensure(t)
		if err != nil || res.Endpoint != ownServerURL || s.rt.stopCount() != 0 || s.rec.last() != "7777" {
			t.Fatalf("res=%+v err=%v stops=%d published=%q; want the own server kept", res, err, s.rt.stopCount(), s.rec.last())
		}
	}
	if got := serviceNotices(hook); got != 1 {
		t.Fatalf("notices = %d; want one per interval", got)
	}
	s.mu.Lock()
	s.serviceNoticeAt = time.Now() // the interval has passed
	s.mu.Unlock()
	if _, err := s.ensure(t); err != nil || serviceNotices(hook) != 2 {
		t.Fatalf("err=%v notices=%d; want another notice after the interval", err, serviceNotices(hook))
	}
}

func TestNoServiceNoticeWithoutUsableService(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(*serviceHost)
	}{
		{"service unreachable", func(s *serviceHost) { s.rt.setProbe(serviceURL, ocruntime.ErrProbeUnreachable) }},
		{"service rejects credentials", func(s *serviceHost) { s.rt.setProbe(serviceURL, errors.New("authentication failed")) }},
		{"service gone", func(s *serviceHost) { s.setService(nil) }},
		{"service not used on this database", func(s *serviceHost) { s.deps.OpenCodeService = nil }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			hook := logtest.NewGlobal()
			t.Cleanup(hook.Reset)
			s := newOwnServerHost(t)
			tc.setup(s)
			if res, err := s.ensure(t); err != nil || res.Endpoint != ownServerURL || s.rt.stopCount() != 0 {
				t.Fatalf("res=%+v err=%v stops=%d; want the own server kept", res, err, s.rt.stopCount())
			}
			if got := serviceNotices(hook); got != 0 {
				t.Fatalf("notices = %d; want none without a usable service", got)
			}
		})
	}
}

// A service that becomes usable after a failed check is reported at the next
// check, not after the full warning interval.
func TestServiceNoticeRetriesSoonAfterFailedCheck(t *testing.T) {
	hook := logtest.NewGlobal()
	t.Cleanup(hook.Reset)
	old := serviceCheckEvery
	serviceCheckEvery = 0
	t.Cleanup(func() { serviceCheckEvery = old })
	s := newOwnServerHost(t)
	s.rt.setProbe(serviceURL, ocruntime.ErrProbeUnreachable)
	if _, err := s.ensure(t); err != nil || serviceNotices(hook) != 0 {
		t.Fatalf("err=%v notices=%d; want no notice while the service is unusable", err, serviceNotices(hook))
	}
	s.rt.setProbe(serviceURL, nil)
	if _, err := s.ensure(t); err != nil || serviceNotices(hook) != 1 {
		t.Fatalf("err=%v notices=%d; want the ready service reported at the next check", err, serviceNotices(hook))
	}
}

// An idle-checked restart reads the outgoing server itself: browsing status
// can miss running turns. Unknown activity keeps the server.
func TestIdleRestartChecksOutgoingServer(t *testing.T) {
	for _, tc := range []struct {
		name     string
		idle     func(*ocruntime.Instance) (bool, error)
		ownProbe error
		restart  bool
	}{
		{name: "idle", idle: func(*ocruntime.Instance) (bool, error) { return true, nil }, restart: true},
		{name: "running turn", idle: func(*ocruntime.Instance) (bool, error) { return false, nil }},
		{name: "activity unknown", idle: func(*ocruntime.Instance) (bool, error) { return false, errors.New("timeout") }},
		{name: "idleness unsupported"},
		{name: "server gone", idle: func(*ocruntime.Instance) (bool, error) { return false, errors.New("refused") }, ownProbe: fmt.Errorf("%w: %w", ocruntime.ErrProbeUnreachable, syscall.ECONNREFUSED), restart: true},
		{name: "live server rejects credentials", idle: func(*ocruntime.Instance) (bool, error) { return false, ocapi.ErrAuthentication }, ownProbe: ocapi.ErrAuthentication},
		{name: "unreachable without refusal", idle: func(*ocruntime.Instance) (bool, error) { return false, errors.New("timeout") }, ownProbe: ocruntime.ErrProbeUnreachable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newOwnServerHost(t)
			s.rt.setIdle(tc.idle)
			if tc.ownProbe != nil {
				s.rt.setProbe(ownServerURL, tc.ownProbe)
			}
			res, err := s.RestartIdleProjectOpencode(t.Context(), hostsvc.EnsureProjectOpencodeRequest{})
			if tc.restart {
				if err != nil || res.Endpoint != serviceURL || s.rt.stopCount() != 1 {
					t.Fatalf("res=%+v err=%v stops=%d; want the switch to the service", res, err, s.rt.stopCount())
				}
				return
			}
			if !errors.Is(err, hostsvc.ErrRuntimeBusy) || s.rt.stopCount() != 0 || s.rec.last() != "7777" {
				t.Fatalf("err=%v stops=%d published=%q; want the busy server kept", err, s.rt.stopCount(), s.rec.last())
			}
		})
	}
}

// gatedStopRuntime holds Stop until released, so a second restart can join
// the first one's flight.
type gatedStopRuntime struct {
	*endpointRuntime
	stopping chan struct{}
	release  chan struct{}
}

func (r gatedStopRuntime) Stop(ctx context.Context, inst *ocruntime.Instance) error {
	close(r.stopping)
	<-r.release
	return r.endpointRuntime.Stop(ctx, inst)
}

type restartOutcome struct {
	res *hostsvc.EnsureRuntimeResult
	err error
}

func startRestart(s *serviceHost, restart func(context.Context, hostsvc.EnsureProjectOpencodeRequest) (*hostsvc.EnsureRuntimeResult, error)) chan restartOutcome {
	done := make(chan restartOutcome, 1)
	go func() {
		res, err := restart(context.Background(), hostsvc.EnsureProjectOpencodeRequest{})
		done <- restartOutcome{res, err}
	}()
	return done
}

// waitFlightCallers waits until n goroutines are inside the shared restart
// flight, so followers have joined before the leader is released.
func waitFlightCallers(t *testing.T, n int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		buf := make([]byte, 1<<20)
		buf = buf[:runtime.Stack(buf, true)]
		if strings.Count(string(buf), "singleflight.(*Group).Do(") >= n {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("fewer than %d callers joined the restart flight", n)
		}
		time.Sleep(time.Millisecond)
	}
}

// A checked restart overlapping a confirmed one must not stop the server the
// confirmed restart just switched to: both share one stop and its result.
func TestOverlappingRestartsShareOneStop(t *testing.T) {
	s := newOwnServerHost(t)
	s.rt.setIdle(func(*ocruntime.Instance) (bool, error) { return true, nil })
	gate := gatedStopRuntime{s.rt, make(chan struct{}), make(chan struct{})}
	s.runtime = gate
	confirmed := startRestart(s, s.RestartProjectOpencode)
	<-gate.stopping
	checked := startRestart(s, s.RestartIdleProjectOpencode)
	waitFlightCallers(t, 2)
	close(gate.release)
	for name, done := range map[string]chan restartOutcome{"confirmed": confirmed, "checked": checked} {
		if out := <-done; out.err != nil || out.res.Endpoint != serviceURL {
			t.Fatalf("%s: res=%+v err=%v; want the shared switch to the service", name, out.res, out.err)
		}
	}
	if s.rt.stopCount() != 1 || s.rt.launchCount() != 1 || s.rec.last() != "49374" {
		t.Fatalf("stops=%d launches=%d published=%q; want one stop and the service routed", s.rt.stopCount(), s.rt.launchCount(), s.rec.last())
	}
}

// A confirmed restart that joined a declined checked one restarts the still
// current server itself instead of reporting the other caller's refusal.
func TestConfirmedRestartRetriesAfterDeclinedCheckedRestart(t *testing.T) {
	s := newOwnServerHost(t)
	checking, release := make(chan struct{}), make(chan struct{})
	var once bool
	s.rt.setIdle(func(*ocruntime.Instance) (bool, error) {
		if !once {
			once = true
			close(checking)
			<-release
		}
		return false, nil
	})
	checked := startRestart(s, s.RestartIdleProjectOpencode)
	<-checking
	confirmed := startRestart(s, s.RestartProjectOpencode)
	waitFlightCallers(t, 2)
	close(release)
	if out := <-checked; !errors.Is(out.err, hostsvc.ErrRuntimeBusy) {
		t.Fatalf("checked: res=%+v err=%v; want the busy refusal", out.res, out.err)
	}
	if out := <-confirmed; out.err != nil || out.res.Endpoint != serviceURL {
		t.Fatalf("confirmed: res=%+v err=%v; want its own switch to the service", out.res, out.err)
	}
	if s.rt.stopCount() != 1 {
		t.Fatalf("stops=%d; want the server stopped once", s.rt.stopCount())
	}
}

// Two confirmed restarts that joined one declined check retry independently;
// whichever retries later must share the switch, not stop the new runtime.
func TestConfirmedRetriesAfterDeclinedCheckShareOneStop(t *testing.T) {
	s := newOwnServerHost(t)
	checking, release := make(chan struct{}), make(chan struct{})
	var once bool
	s.rt.setIdle(func(*ocruntime.Instance) (bool, error) {
		if !once {
			once = true
			close(checking)
			<-release
		}
		return false, nil
	})
	checked := startRestart(s, s.RestartIdleProjectOpencode)
	<-checking
	first := startRestart(s, s.RestartProjectOpencode)
	second := startRestart(s, s.RestartProjectOpencode)
	waitFlightCallers(t, 3)
	close(release)
	if out := <-checked; !errors.Is(out.err, hostsvc.ErrRuntimeBusy) {
		t.Fatalf("checked: err=%v; want the busy refusal", out.err)
	}
	for name, done := range map[string]chan restartOutcome{"first": first, "second": second} {
		if out := <-done; out.err != nil || out.res.Endpoint != serviceURL {
			t.Fatalf("%s: res=%+v err=%v; want the shared switch to the service", name, out.res, out.err)
		}
	}
	if s.rt.stopCount() != 1 || s.rt.launchCount() != 1 {
		t.Fatalf("stops=%d launches=%d; want one stop and no relaunch", s.rt.stopCount(), s.rt.launchCount())
	}
}

// A retry bound to a server another restart already replaced shares the
// current runtime instead of stopping it.
func TestRestartBoundToReplacedServerSharesCurrentRuntime(t *testing.T) {
	s := newOwnServerHost(t)
	old := *s.currentInstance(machineRoot())
	if _, err := s.RestartProjectOpencode(t.Context(), hostsvc.EnsureProjectOpencodeRequest{}); err != nil {
		t.Fatal(err)
	}
	res, err := s.ensureMachine(t.Context(), "", func(ctx context.Context, root string) (*hostsvc.EnsureRuntimeResult, error) {
		return s.restartIfCurrent(ctx, root, old)
	}, restartFlight)
	if err != nil || res.Endpoint != serviceURL || s.rt.stopCount() != 1 {
		t.Fatalf("res=%+v err=%v stops=%d; want the current service shared without another stop", res, err, s.rt.stopCount())
	}
}

func TestIdleRestartRefusedWhenOpenCodeDisabled(t *testing.T) {
	h := New(Deps{Runtime: &fakeRuntime{}, PlatformEnabled: func(string) bool { return false }})
	if _, err := h.RestartIdleProjectOpencode(t.Context(), hostsvc.EnsureProjectOpencodeRequest{}); err == nil {
		t.Fatal("disabled OpenCode restarted")
	}
}

// /restart-opencode is the user's switch: it accepts interrupting turns.
func TestRestartSwitchesOwnServerToLaterService(t *testing.T) {
	s := newOwnServerHost(t)
	res, err := s.RestartProjectOpencode(t.Context(), hostsvc.EnsureProjectOpencodeRequest{})
	if err != nil || res.Endpoint != serviceURL || res.Runtime.Kind != ocruntime.KindService {
		t.Fatalf("res=%+v err=%v; want the background service", res, err)
	}
	if s.rt.stopCount() != 1 || s.rt.launchCount() != 1 || s.store.has(machineRoot()) || s.rec.last() != "49374" {
		t.Fatalf("stops=%d launches=%d persisted=%v published=%q; want own server stopped and the service routed",
			s.rt.stopCount(), s.rt.launchCount(), s.store.has(machineRoot()), s.rec.last())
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
