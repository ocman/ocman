package queuesvc

import (
	"context"
	"errors"
	"testing"

	"github.com/ocman/ocman/internal/platforms"
)

// The delivery fence spans the head read, the send and the durable dequeue.
// A refused fence holds the head without spending its failure budget.
func TestDeliveryFenceSpansSendAndDequeue(t *testing.T) {
	store := &memStore{}
	var events []string
	sender := &recSender{onSend: func() { events = append(events, "send") }}
	svc := New(store, sender, statusStub{ok: true}, nil)
	fenceErr := ErrDeferred
	svc.WithDeliveryFence(func(_ context.Context, platform, id string) (func(), error) {
		if platform != "opencode" || id != "s1" {
			t.Errorf("fenced %s %s", platform, id)
		}
		if fenceErr != nil {
			return nil, fenceErr
		}
		events = append(events, "admit")
		return func() {
			n, _ := store.CountQueuedMessages(context.Background(), "opencode", "s1")
			events = append(events, map[bool]string{true: "release after dequeue", false: "release before dequeue"}[n == 0])
		}, nil
	})
	if err := svc.Enqueue(t.Context(), "opencode", true, platforms.SendMessageRequest{SessionID: "s1", Message: "held"}); err != nil {
		t.Fatal(err)
	}
	for _, refused := range []error{ErrDeferred, errors.New("binding unreadable")} {
		fenceErr = refused
		svc.Flush(t.Context(), "opencode", "s1")
		if len(sender.messages()) != 0 || store.msgs[0].Attempts != 0 {
			t.Fatalf("refused fence (%v): sent %v attempts %d", refused, sender.messages(), store.msgs[0].Attempts)
		}
	}
	fenceErr = nil
	svc.Flush(t.Context(), "opencode", "s1")
	if got := sender.messages(); len(got) != 1 || len(events) != 3 || events[0] != "admit" || events[1] != "send" || events[2] != "release after dequeue" {
		t.Fatalf("sent %v events %v", got, events)
	}
}
