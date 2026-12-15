package sessionsvc

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/ocman/ocman/internal/platforms"
)

type nativeWorkPlatform struct {
	*fakePlatform
	stopped []string
}

func (p *nativeWorkPlatform) NativeWork(context.Context, string) ([]platforms.NativeWork, error) {
	return nil, nil
}

func (p *nativeWorkPlatform) StopNativeWork(_ context.Context, id string, ids []string) error {
	p.stopped = append(append(p.stopped, id), ids...)
	return nil
}

// Stopping native work mutates the owner's provider, so it holds the
// session's worktree activity lease like Abort, and a denied lease never
// reaches the provider.
func TestStopNativeWorkRequiresActivityAdmission(t *testing.T) {
	p := &nativeWorkPlatform{fakePlatform: &fakePlatform{id: "opencode", available: true}}
	denied := errors.New("worktree is being removed")
	deny, admitted, released := true, 0, 0
	svc := New(&fakeRegistry{byID: map[platforms.ID]platforms.Platform{p.ID(): p}}, Hooks{
		BeginActivity: func(ctx context.Context, owner platforms.Platform, id string) (context.Context, func(), error) {
			if owner != p || id != "s" {
				t.Fatalf("wrong identity: %v %s", owner, id)
			}
			if deny {
				return ctx, nil, denied
			}
			admitted++
			return ctx, func() { released++ }, nil
		},
	})
	if err := svc.StopNativeWork(t.Context(), "opencode", "s", []string{"w1"}); !errors.Is(err, denied) || len(p.stopped) != 0 {
		t.Fatalf("denied stop = %v, provider calls %v", err, p.stopped)
	}
	deny = false
	if err := svc.StopNativeWork(t.Context(), "opencode", "s", []string{"w1"}); err != nil || !slices.Equal(p.stopped, []string{"s", "w1"}) {
		t.Fatalf("stop = %v, provider calls %v", err, p.stopped)
	}
	if admitted != 1 || released != 1 {
		t.Fatalf("lease not scoped to the stop: %d %d", admitted, released)
	}
	if err := svc.StopNativeWork(t.Context(), "opencode", "s", nil); err != nil || admitted != 1 {
		t.Fatalf("stopping nothing = %v, admitted %d", err, admitted)
	}

	plain := &fakePlatform{id: "opencode", available: true}
	svc = New(&fakeRegistry{byID: map[platforms.ID]platforms.Platform{plain.ID(): plain}}, Hooks{})
	if err := svc.StopNativeWork(t.Context(), "opencode", "s", []string{"w1"}); !errors.Is(err, platforms.ErrUnsupported) {
		t.Fatalf("platform without native work = %v", err)
	}
}
