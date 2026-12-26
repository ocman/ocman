package local

import (
	"context"
	"errors"
	"testing"

	"github.com/ocman/ocman/internal/hostsvc"
	"github.com/ocman/ocman/internal/ocruntime"
	ocv2 "github.com/ocman/ocman/internal/platforms/opencode/apiv2"
)

// unpreparedRuntime fails before it can start a process.
type unpreparedRuntime struct {
	*fakeRuntime
	err error
}

func (r *unpreparedRuntime) Launch(ctx context.Context, spec ocruntime.LaunchSpec) (*ocruntime.Instance, error) {
	if r.err != nil {
		return nil, r.err
	}
	return r.fakeRuntime.Launch(ctx, spec)
}

// A confirmed stop stays known while nothing could have started since.
func TestFailedRestartKeepsTheConfirmedStop(t *testing.T) {
	broken := errors.New("broken")
	for _, tc := range []struct {
		name string
		fail func(*Host, *unpreparedRuntime, *fakeRuntime)
		want bool
	}{
		{"preparing skills", func(h *Host, _ *unpreparedRuntime, _ *fakeRuntime) {
			h.deps.PrepareOpenCodeLaunch = func() error { return broken }
		}, true},
		{"preparing the runtime", func(_ *Host, r *unpreparedRuntime, _ *fakeRuntime) { r.err = broken }, true},
		{"launch attempted", func(_ *Host, _ *unpreparedRuntime, rt *fakeRuntime) { rt.launchErr = broken }, false},
		{"service may run", func(h *Host, _ *unpreparedRuntime, _ *fakeRuntime) {
			h.deps.OpenCodeService = func() (ocv2.Service, error) { return ocv2.Service{}, errors.New("unreadable registration") }
			h.deps.PrepareOpenCodeLaunch = func() error { return broken }
		}, false},
		{"no service registered", func(h *Host, _ *unpreparedRuntime, _ *fakeRuntime) {
			h.deps.OpenCodeService = func() (ocv2.Service, error) { return ocv2.Service{}, ocv2.ErrNoService }
			h.deps.PrepareOpenCodeLaunch = func() error { return broken }
		}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, rt, _, rec, _ := v2Host(t)
			wrapped := &unpreparedRuntime{fakeRuntime: rt}
			h.runtime = wrapped
			req := hostsvc.EnsureProjectOpencodeRequest{}
			if _, err := h.EnsureProjectOpencode(t.Context(), req); err != nil {
				t.Fatal(err)
			}
			tc.fail(h, wrapped, rt)
			if _, err := h.RestartProjectOpencode(t.Context(), req); !errors.Is(err, broken) {
				t.Fatalf("restart error = %v", err)
			}
			if rt.stopCount() != 1 || rec.isStopped() != tc.want {
				t.Fatalf("stops = %d, reported stopped = %v, want %v", rt.stopCount(), rec.isStopped(), tc.want)
			}
		})
	}
}
