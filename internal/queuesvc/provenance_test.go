package queuesvc

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/platforms"
)

func anyone(string) bool { return true }

func TestEnqueueFromReportsDeliveryAndRecordsProvenance(t *testing.T) {
	store, sender := &memStore{}, &recSender{}
	svc := New(store, sender, statusStub{ok: true}, nil)
	got, err := svc.EnqueueFrom(t.Context(), "mcp:a", "p", false, platforms.SendMessageRequest{SessionID: "idle", Message: "now"})
	if err != nil || !got.Sent || got.ID == "" || len(sender.messages()) != 1 {
		t.Fatalf("idle = %+v, %v, sent %v", got, err, sender.messages())
	}
	got, err = svc.EnqueueFrom(t.Context(), "mcp:a", "p", true, platforms.SendMessageRequest{SessionID: "held", Message: "later"})
	if err != nil || got.Sent {
		t.Fatalf("held = %+v, %v", got, err)
	}
	rows, err := svc.List(t.Context(), "p", "held")
	if err != nil || len(rows) != 1 || rows[0].ID != got.ID || rows[0].QueuedBy != "mcp:a" {
		t.Fatalf("rows = %+v, %v", rows, err)
	}
}

func TestRemoveIfChecksSessionAndProvenance(t *testing.T) {
	notified := 0
	svc := New(&memStore{}, &recSender{}, statusStub{ok: true}, func(context.Context, string, string) { notified++ })
	held, err := svc.EnqueueFrom(t.Context(), "", "p", true, platforms.SendMessageRequest{SessionID: "s", Message: "user's"})
	if err != nil {
		t.Fatal(err)
	}
	notified = 0
	if err := svc.RemoveIf(t.Context(), "p", "s", held.ID, func(by string) bool { return by != "" }); !errors.Is(err, ErrNotRemovable) {
		t.Fatalf("user's message = %v", err)
	}
	for _, key := range []sessionKey{{"p", "other"}, {"r-1:p", "s"}} {
		if err := svc.RemoveIf(t.Context(), key.Platform, key.SessionID, held.ID, anyone); !errors.Is(err, ErrNotHeld) {
			t.Fatalf("%+v = %v", key, err)
		}
	}
	if notified != 0 {
		t.Fatal("a refused removal announced a queue change")
	}
	if err := svc.RemoveIf(t.Context(), "p", "s", held.ID, anyone); err != nil || notified != 1 {
		t.Fatalf("remove = %v, notified %d", err, notified)
	}
	if err := svc.RemoveIf(t.Context(), "p", "s", held.ID, anyone); !errors.Is(err, ErrNotHeld) {
		t.Fatalf("second remove = %v", err)
	}
}

// A cancel racing the delivery must not claim success for a sent message.
func TestRemoveIfWaitsForRunningDelivery(t *testing.T) {
	sending, finish := make(chan struct{}), make(chan struct{})
	sender := &recSender{onSend: func() { close(sending); <-finish }}
	svc := New(&memStore{}, sender, statusStub{ok: true}, nil)
	held, err := svc.EnqueueFrom(t.Context(), "mcp", "p", true, platforms.SendMessageRequest{SessionID: "s", Message: "go"})
	if err != nil {
		t.Fatal(err)
	}
	go svc.Flush(t.Context(), "p", "s")
	<-sending
	result := make(chan error, 1)
	go func() { result <- svc.RemoveIf(t.Context(), "p", "s", held.ID, anyone) }()
	select {
	case err := <-result:
		t.Fatalf("cancel answered during delivery: %v", err)
	case <-time.After(20 * time.Millisecond):
	}
	close(finish)
	if err := <-result; !errors.Is(err, ErrNotHeld) {
		t.Fatalf("cancel after delivery = %v", err)
	}
}

type failingStore struct {
	*memStore
	err error
}

func (s failingStore) DeleteQueuedMessage(context.Context, string) (bool, error) { return false, s.err }

func TestRemoveIfDeleteFailures(t *testing.T) {
	failure := errors.New("disk")
	for _, tc := range []struct{ store, want error }{{failure, failure}, {nil, ErrNotHeld}} {
		svc := New(failingStore{&memStore{}, tc.store}, &recSender{}, statusStub{ok: true}, nil)
		held, err := svc.EnqueueFrom(t.Context(), "mcp", "p", true, platforms.SendMessageRequest{SessionID: "s", Message: "go"})
		if err != nil {
			t.Fatal(err)
		}
		if err := svc.RemoveIf(t.Context(), "p", "s", held.ID, anyone); !errors.Is(err, tc.want) {
			t.Fatalf("remove = %v, want %v", err, tc.want)
		}
	}
	// Delivered, but its row could not be deleted yet.
	svc := New(failingStore{&memStore{}, failure}, &recSender{}, statusStub{ok: true}, nil)
	sent, err := svc.EnqueueFrom(t.Context(), "mcp", "p", false, platforms.SendMessageRequest{SessionID: "s", Message: "go"})
	if err != nil || !sent.Sent {
		t.Fatalf("sent = %+v, %v", sent, err)
	}
	if err := svc.RemoveIf(t.Context(), "p", "s", sent.ID, anyone); !errors.Is(err, ErrNotHeld) {
		t.Fatalf("delivered message = %v", err)
	}
}

// An abandoned cancel must not keep waiting, and holding the caller's
// conversation lock, until a slow delivery ends.
func TestRemoveIfStopsWaitingWhenCancelled(t *testing.T) {
	sending, finish := make(chan struct{}), make(chan struct{})
	svc := New(&memStore{}, &recSender{onSend: func() { close(sending); <-finish }}, statusStub{ok: true}, nil)
	held, err := svc.EnqueueFrom(t.Context(), "mcp", "p", true, platforms.SendMessageRequest{SessionID: "s", Message: "go"})
	if err != nil {
		t.Fatal(err)
	}
	flushed := make(chan struct{})
	go func() { svc.Flush(t.Context(), "p", "s"); close(flushed) }()
	<-sending
	ctx, cancel := context.WithCancel(t.Context())
	result := make(chan error, 1)
	go func() { result <- svc.RemoveIf(ctx, "p", "s", held.ID, anyone) }()
	cancel()
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Errorf("abandoned cancel = %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Error("abandoned cancel still waits for the delivery")
	}
	close(finish)
	<-flushed
	svc.mu.Lock()
	defer svc.mu.Unlock()
	if len(svc.locks) != 0 {
		t.Fatalf("abandoned cancel leaked %d locks", len(svc.locks))
	}
}
