package server

import (
	"context"
	"testing"

	"github.com/ocman/ocman/internal/ocruntime"
)

type recoveryWiringRuntime struct {
	fakeRuntime
	launches, stops, probes int
	stop                    func() error
	beforeLaunch            func() error
	probe                   func(*ocruntime.Instance) error
	stopInstances           []ocruntime.Instance
}

func TestOpencodeReplacementStoppedState(t *testing.T) {
	if stopped, err := (&Server{}).opencodeReplacementStopped(t.Context(), "/root"); err != nil || stopped {
		t.Fatalf("nil state: %t %v", stopped, err)
	}
	srv, _ := newSessionsTestServer(t)
	if stopped, err := srv.opencodeReplacementStopped(t.Context(), "/root"); err != nil || stopped {
		t.Fatalf("missing phase: %t %v", stopped, err)
	}
	if err := srv.stateDB.PrepareSessionInterruptions(t.Context(), "opencode", "/root", nil); err != nil {
		t.Fatal(err)
	}
	if stopped, err := srv.opencodeReplacementStopped(t.Context(), "/root"); err != nil || stopped {
		t.Fatalf("preparation claimed closure: %t %v", stopped, err)
	}
	if err := srv.stateDB.MarkReplacementStopped(t.Context(), "opencode", "/root"); err != nil {
		t.Fatal(err)
	}
	if stopped, err := srv.opencodeReplacementStopped(t.Context(), "/root"); err != nil || !stopped {
		t.Fatalf("closure not exposed: %t %v", stopped, err)
	}
	if err := srv.stateDB.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := srv.opencodeReplacementStopped(t.Context(), "/root"); err == nil {
		t.Fatal("state lookup failure was hidden")
	}
}

func (r *recoveryWiringRuntime) Launch(ctx context.Context, spec ocruntime.LaunchSpec) (*ocruntime.Instance, error) {
	r.launches++
	if r.beforeLaunch != nil {
		if err := r.beforeLaunch(); err != nil {
			return nil, err
		}
	}
	return r.fakeRuntime.Launch(ctx, spec)
}

func (r *recoveryWiringRuntime) Probe(_ context.Context, inst *ocruntime.Instance) error {
	r.probes++
	if r.probe != nil {
		return r.probe(inst)
	}
	return nil
}
func (r *recoveryWiringRuntime) Stop(_ context.Context, inst *ocruntime.Instance) error {
	r.stops++
	r.stopInstances = append(r.stopInstances, *inst)
	return r.stop()
}
