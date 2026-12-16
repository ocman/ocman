package queuesvc

import (
	"context"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/state"
	"testing"
)

func TestSwitchDeliveryGuard(t *testing.T) {
	store := &memStore{}
	var notified sessionKey
	svc := New(store, &recSender{}, statusStub{}, func(_ context.Context, p, id string) { notified = sessionKey{Platform: p, SessionID: id} })
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	dst := sessionKey{Platform: "new", SessionID: "dest"}
	svc.WithSwitchSender(func(read context.Context, _ state.QueuedMessage, _ platforms.SendMessageRequest, reserve func(string, string) error) (SwitchDelivery, error) {
		if read.Done() == nil {
			t.Error("switch survey lost deadline")
		}
		if err := reserve(dst.Platform, dst.SessionID); err != nil {
			t.Fatal(err)
		}
		cancel()
		return SwitchDelivery{Send: func(ctx context.Context) error { return ctx.Err() }}, nil
	})
	if err := svc.EnqueueSwitch(ctx, "old", "new", platforms.SendMessageRequest{SessionID: "src", Message: "test"}); err != nil {
		t.Fatal(err)
	}
	svc.Flush(ctx, "old", "src")
	if _, ok := svc.currentDrainGuard(dst); !ok || notified != dst {
		t.Errorf("wrong delivery receipt: guarded=%v notified=%v", ok, notified)
	}
}
