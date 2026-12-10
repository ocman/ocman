package local

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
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

// flightTracker counts callers registered with a runtime flight, so a test
// releases a leader only after its followers actually joined it.
type flightTracker struct {
	mu     sync.Mutex
	joined int
	change chan struct{}
	// beforeJoin, when set, runs before the nth (0-based) join attempt.
	beforeJoin map[int]func()
	joins      int
}

func trackFlights(s *serviceHost) *flightTracker {
	f := &flightTracker{change: make(chan struct{}), beforeJoin: map[int]func(){}}
	s.flightHook = func(stage, _ string) {
		f.mu.Lock()
		switch stage {
		case "join":
			hook := f.beforeJoin[f.joins]
			f.joins++
			f.mu.Unlock()
			if hook != nil {
				hook()
			}
			return
		case "joined":
			f.joined++
			close(f.change)
			f.change = make(chan struct{})
		}
		f.mu.Unlock()
	}
	return f
}

// testWait bounds every gate and flight wait; t.Context() alone cannot end a
// wait that blocks the test from finishing.
const testWait = 5 * time.Second

// newGate returns a channel and an idempotent release that also runs at
// cleanup, so a failing test never leaves a goroutine blocked on it.
func newGate(t *testing.T) (chan struct{}, func()) {
	ch := make(chan struct{})
	var once sync.Once
	release := func() { once.Do(func() { close(ch) }) }
	t.Cleanup(release)
	return ch, release
}

func (f *flightTracker) wait(t *testing.T, n int) {
	t.Helper()
	deadline := time.After(testWait)
	for {
		f.mu.Lock()
		joined, change := f.joined, f.change
		f.mu.Unlock()
		if joined >= n {
			return
		}
		select {
		case <-change:
		case <-deadline:
			t.Fatalf("only %d of %d callers joined the restart flight", joined, n)
		}
	}
}

func (f *flightTracker) onJoin(n int, hook func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.beforeJoin[n] = hook
}

func receive[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(testWait):
		t.Fatal("timed out")
		panic("unreachable")
	}
}

// A checked restart overlapping a confirmed one must not stop the server the
// confirmed restart just switched to: both share one stop and its result.
func TestOverlappingRestartsShareOneStop(t *testing.T) {
	s := newOwnServerHost(t)
	s.rt.setIdle(func(*ocruntime.Instance) (bool, error) { return true, nil })
	stopGate, releaseStop := newGate(t)
	gate := gatedStopRuntime{s.rt, make(chan struct{}), stopGate}
	s.runtime = gate
	flights := trackFlights(s)
	confirmed := startRestart(s, s.RestartProjectOpencode)
	receive(t, gate.stopping)
	checked := startRestart(s, s.RestartIdleProjectOpencode)
	flights.wait(t, 2)
	releaseStop()
	for name, done := range map[string]chan restartOutcome{"confirmed": confirmed, "checked": checked} {
		if out := receive(t, done); out.err != nil || out.res.Endpoint != serviceURL {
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
	checking := make(chan struct{})
	release, releaseCheck := newGate(t)
	var once bool
	s.rt.setIdle(func(*ocruntime.Instance) (bool, error) {
		if !once {
			once = true
			close(checking)
			<-release
		}
		return false, nil
	})
	flights := trackFlights(s)
	checked := startRestart(s, s.RestartIdleProjectOpencode)
	receive(t, checking)
	confirmed := startRestart(s, s.RestartProjectOpencode)
	flights.wait(t, 2)
	releaseCheck()
	if out := receive(t, checked); !errors.Is(out.err, hostsvc.ErrRuntimeBusy) {
		t.Fatalf("checked: res=%+v err=%v; want the busy refusal", out.res, out.err)
	}
	if out := receive(t, confirmed); out.err != nil || out.res.Endpoint != serviceURL {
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
	checking := make(chan struct{})
	release, releaseCheck := newGate(t)
	var once bool
	s.rt.setIdle(func(*ocruntime.Instance) (bool, error) {
		if !once {
			once = true
			close(checking)
			<-release
		}
		return false, nil
	})
	flights := trackFlights(s)
	checked := startRestart(s, s.RestartIdleProjectOpencode)
	receive(t, checking)
	first := startRestart(s, s.RestartProjectOpencode)
	second := startRestart(s, s.RestartProjectOpencode)
	flights.wait(t, 3)
	releaseCheck()
	if out := receive(t, checked); !errors.Is(out.err, hostsvc.ErrRuntimeBusy) {
		t.Fatalf("checked: err=%v; want the busy refusal", out.err)
	}
	for name, done := range map[string]chan restartOutcome{"first": first, "second": second} {
		if out := receive(t, done); out.err != nil || out.res.Endpoint != serviceURL {
			t.Fatalf("%s: res=%+v err=%v; want the shared switch to the service", name, out.res, out.err)
		}
	}
	if s.rt.stopCount() != 1 || s.rt.launchCount() != 1 {
		t.Fatalf("stops=%d launches=%d; want one stop and no relaunch", s.rt.stopCount(), s.rt.launchCount())
	}
}

// A confirmed waiter bound to a server another restart replaced can later join
// a checked restart of the replacement that declines. It must keep its
// original target and share that replacement's result, not stop the new server.
func TestDelayedConfirmedWaiterNeverStopsBusyReplacement(t *testing.T) {
	s := newOwnServerHost(t)
	s.setService(nil) // the replacement is ocman's own server again
	const replacementURL = "http://127.0.0.1:7778"
	s.rt.launchEndpoint = func() string { return replacementURL }
	oldChecked, newChecked := make(chan struct{}), make(chan struct{})
	oldServerGate, releaseOld := newGate(t)
	replacementGate, releaseNew := newGate(t)
	s.rt.setIdle(func(inst *ocruntime.Instance) (bool, error) {
		if inst.Endpoint == ownServerURL {
			close(oldChecked)
			<-oldServerGate
		} else {
			close(newChecked)
			<-replacementGate
		}
		return false, nil
	})
	flights := trackFlights(s)
	retrying := make(chan struct{})
	retryGate, resumeRetry := newGate(t)
	flights.onJoin(2, func() { close(retrying); <-retryGate }) // the waiter's retry

	checkOld := startRestart(s, s.RestartIdleProjectOpencode) // join 0
	receive(t, oldChecked)
	waiter := startRestart(s, s.RestartProjectOpencode) // join 1
	flights.wait(t, 2)
	releaseOld()
	if out := receive(t, checkOld); !errors.Is(out.err, hostsvc.ErrRuntimeBusy) {
		t.Fatalf("old check: err=%v; want the busy refusal", out.err)
	}
	receive(t, retrying)
	replaced := receive(t, startRestart(s, s.RestartProjectOpencode)) // join 3
	if replaced.err != nil || replaced.res.Endpoint != replacementURL {
		t.Fatalf("replacement: res=%+v err=%v; want ocman's new server", replaced.res, replaced.err)
	}
	checkNew := startRestart(s, s.RestartIdleProjectOpencode) // join 4
	receive(t, newChecked)
	resumeRetry()
	flights.wait(t, 5) // the waiter joined the replacement's check
	releaseNew()
	if out := receive(t, checkNew); !errors.Is(out.err, hostsvc.ErrRuntimeBusy) {
		t.Fatalf("new check: err=%v; want the busy refusal", out.err)
	}
	out := receive(t, waiter)
	if out.err != nil || out.res.Endpoint != replacementURL {
		t.Fatalf("waiter: res=%+v err=%v; want the replacement's result", out.res, out.err)
	}
	if s.rt.stopCount() != 1 || s.rec.last() != "7778" {
		t.Fatalf("stops=%d published=%q; want the busy replacement kept", s.rt.stopCount(), s.rec.last())
	}
}

// A recorded restart result whose endpoint is no longer routed must never be
// returned (and so republished); the routed server is shared instead, and
// nothing is shared once routing is lost.
func TestRestartBoundToReplacedServerNeverReturnsStaleEndpoint(t *testing.T) {
	s := newOwnServerHost(t)
	old := *s.currentInstance(machineRoot())
	if res, err := s.RestartProjectOpencode(t.Context(), hostsvc.EnsureProjectOpencodeRequest{}); err != nil || res.Endpoint != serviceURL {
		t.Fatalf("res=%+v err=%v; want the switch to the service", res, err)
	}
	moved := &ocruntime.Instance{Endpoint: "http://127.0.0.1:49999", Kind: ocruntime.KindService, PID: 4243}
	s.setInstance(machineRoot(), moved)
	s.authorizeInstance(machineRoot(), moved)
	if res, err := s.replacedResult(t.Context(), "", old); err != nil || res.Endpoint != moved.Endpoint {
		t.Fatalf("res=%+v err=%v; want the currently routed service, not the recorded one", res, err)
	}
	s.revokeInstanceAuthorization(machineRoot())
	if res, err := s.replacedResult(t.Context(), "", old); !errors.Is(err, errRestartTargetReplaced) {
		t.Fatalf("res=%+v err=%v; want no result once routing is lost", res, err)
	}
}

func TestRestartBoundToUnknownReplacementFails(t *testing.T) {
	s := newOwnServerHost(t)
	gone := ocruntime.Instance{Endpoint: "http://127.0.0.1:1", ID: "gone"}
	s.clearInstance(machineRoot())
	if _, err := s.replacedResult(t.Context(), "", gone); !errors.Is(err, errRestartTargetReplaced) {
		t.Fatalf("err=%v; want the unknown replacement reported", err)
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
