package queuemod

import (
	"context"
	"errors"
	"testing"

	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/platforms/platformtest"
	"github.com/ocman/ocman/internal/queuesvc"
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

// The platform may drop a message from its own queue, after ocman recorded what
// it shares. So a message only ocman can complete waits for that queue to empty.
func TestMessageHeldHereNeverJoinsTheNativeQueue(t *testing.T) {
	adapter := &nativeQueueFake{Fake: &platformtest.Fake{}, held: []platforms.NativeQueuedMessage{{ID: "msg_1"}}}
	var prepared []string
	m := NewModule(Deps{
		Store:    statetest.Open(t),
		Adapter:  func(context.Context, string, string) (platforms.Platform, bool) { return adapter, true },
		HoldHere: func(req platforms.SendMessageRequest) bool { return req.Message == "ours" },
		PrepareSend: func(_ context.Context, _ string, req platforms.SendMessageRequest) (func(context.Context) error, error) {
			prepared = append(prepared, req.Message+req.Delivery)
			return func(context.Context) error { return nil }, nil
		},
	})
	send := func(message string) error {
		_, err := m.PrepareSend(t.Context(), "opencode", platforms.SendMessageRequest{SessionID: "s1", Message: message})
		return err
	}
	if err := send("ours"); !errors.Is(err, queuesvc.ErrDeferred) || len(prepared) != 0 {
		t.Fatalf("behind a native queue = %v, prepared %q", err, prepared)
	}
	if err := send("plain"); err != nil || prepared[0] != "plainqueue" {
		t.Fatalf("plain = %v, prepared %q", err, prepared)
	}
	adapter.held, adapter.err = nil, errors.New("unreachable")
	if err := send("ours"); !errors.Is(err, queuesvc.ErrDeferred) || len(prepared) != 1 {
		t.Fatalf("behind an unreadable native queue = %v, prepared %q", err, prepared)
	}
	adapter.err = nil
	if err := send("ours"); err != nil || prepared[1] != "ours" {
		t.Fatalf("after the native queue = %v, prepared %q", err, prepared)
	}
}
