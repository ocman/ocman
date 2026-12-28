package sessionlifecycle

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/platforms"
	log "github.com/sirupsen/logrus"
	logtest "github.com/sirupsen/logrus/hooks/test"
)

type compactSessions struct {
	Sessions
	compact func(context.Context) error
}

func (s compactSessions) Compact(ctx context.Context, _ string, _ platforms.CompactRequest) error {
	return s.compact(ctx)
}

func compactModule(compact func(context.Context) error) *Module {
	return NewModule(Deps{Sessions: func() Sessions { return compactSessions{compact: compact} }})
}

func TestCompactDetachedReturnsThePlatformsAnswer(t *testing.T) {
	for _, want := range []error{nil, platforms.ErrBusy} {
		m := compactModule(func(context.Context) error { return want })
		if err := m.CompactDetached(t.Context(), "p", platforms.CompactRequest{}, time.Minute); !errors.Is(err, want) {
			t.Fatalf("compact = %v", err)
		}
	}
	m := compactModule(func(context.Context) error { panic("private") })
	if err := m.CompactDetached(t.Context(), "p", platforms.CompactRequest{}, time.Minute); err == nil {
		t.Fatal("a panic reads as success")
	}
}

// A slow platform keeps compacting after the caller left.
func TestCompactDetachedOutlivesTheCaller(t *testing.T) {
	hook := logtest.NewGlobal()
	t.Cleanup(func() { log.StandardLogger().ReplaceHooks(make(log.LevelHooks)) })
	for name, grace := range map[string]time.Duration{"grace passed": time.Millisecond, "caller gone": time.Minute} {
		t.Run(name, func(t *testing.T) {
			hook.Reset()
			finish := make(chan struct{})
			m := compactModule(func(ctx context.Context) error {
				<-finish
				return errors.Join(ctx.Err(), errors.New("provider failed"))
			})
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if name == "caller gone" {
				cancel()
			}
			err := m.CompactDetached(ctx, "p", platforms.CompactRequest{SessionID: "s"}, grace)
			if name == "caller gone" != errors.Is(err, context.Canceled) || name != "caller gone" && err != nil {
				t.Fatalf("compact = %v", err)
			}
			close(finish)
			m.workers.Close()
			if entry := hook.LastEntry(); entry == nil || entry.Data["session_id"] != "s" || errors.Is(entry.Data["error"].(error), context.Canceled) {
				t.Fatalf("log = %+v", entry)
			}
		})
	}
}

func TestCompactDetachedStopsWithTheServer(t *testing.T) {
	m := compactModule(func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() })
	lifetime, stop := context.WithCancel(t.Context())
	m.workers.Bind(lifetime)
	if err := m.CompactDetached(t.Context(), "p", platforms.CompactRequest{}, time.Millisecond); err != nil {
		t.Fatal(err)
	}
	stop()
	m.workers.Close()
	if err := m.CompactDetached(t.Context(), "p", platforms.CompactRequest{}, time.Minute); err == nil {
		t.Fatal("compact started after shutdown")
	}
}
