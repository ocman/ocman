package queuemod

import (
	"context"
	"errors"
	"testing"

	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/platforms/platformtest"
	"github.com/ocman/ocman/internal/state/statetest"
)

type nativeQueueFake struct {
	*platformtest.Fake
	held []platforms.NativeQueuedMessage
	err  error
}

func (f nativeQueueFake) NativeQueued(context.Context, string) ([]platforms.NativeQueuedMessage, error) {
	return f.held, f.err
}

func (nativeQueueFake) CancelNativeQueued(context.Context, platforms.CancelNativeQueuedRequest) error {
	return nil
}

// Switch admission must not mistake an unreadable native queue for an empty one.
func TestHeldFailsClosedOnUncertainNativeQueue(t *testing.T) {
	for _, tc := range []struct {
		name    string
		adapter platforms.Platform
		held    bool
		wantErr bool
	}{
		{"empty", nativeQueueFake{Fake: &platformtest.Fake{}}, false, false},
		{"held", nativeQueueFake{Fake: &platformtest.Fake{}, held: []platforms.NativeQueuedMessage{{ID: "msg_1"}}}, true, false},
		{"unsupported", nativeQueueFake{Fake: &platformtest.Fake{}, err: platforms.ErrUnsupported}, false, false},
		{"no native queue", &platformtest.Fake{}, false, false},
		{"read failure", nativeQueueFake{Fake: &platformtest.Fake{}, err: errors.New("unreachable")}, false, true},
		{"unroutable", nil, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := NewModule(Deps{Store: statetest.Open(t), Adapter: func(context.Context, string, string) (platforms.Platform, bool) {
				return tc.adapter, tc.adapter != nil
			}})
			held, err := m.Held(t.Context(), "codex", "s1")
			if held != tc.held || (err != nil) != tc.wantErr {
				t.Fatalf("Held = %v, %v", held, err)
			}
		})
	}
}
