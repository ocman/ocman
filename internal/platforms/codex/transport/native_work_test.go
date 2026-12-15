package codextransport

import (
	"context"
	"testing"

	"github.com/ocman/ocman/internal/platforms"
)

// Native work is read from and stopped by the supervisor that owns the thread.
func TestNativeWorkThroughSupervisor(t *testing.T) {
	r := newRig(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	p := r.platform(ctx)
	if err := p.StopNativeWork(ctx, "thr", nil); err != nil || p.current() != nil {
		t.Fatalf("stopping nothing = %v, launched %v", err, p.current() != nil)
	}
	if _, err := p.CreateSession(ctx, platforms.CreateSessionRequest{Directory: "/repo"}); err != nil {
		t.Fatal(err)
	}
	work, err := p.NativeWork(ctx, "thr")
	if err != nil || work == nil || len(work) != 0 {
		t.Fatalf("work = %#v %v", work, err)
	}
	if err := p.StopNativeWork(ctx, "thr", []string{"codex-goal"}); err != nil {
		t.Fatalf("stopping a goal that does not run = %v", err)
	}
}
