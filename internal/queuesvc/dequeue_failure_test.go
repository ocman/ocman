package queuesvc

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/state"
)

// lockedDeletes is a store that cannot record deliveries while failing is set.
type lockedDeletes struct {
	*memStore
	failing bool
	onHead  func() // runs after the head is copied out
}

func (s *lockedDeletes) HeadQueuedMessage(ctx context.Context, platform, sessionID string) (*state.QueuedMessage, error) {
	head, err := s.memStore.HeadQueuedMessage(ctx, platform, sessionID)
	if s.onHead != nil {
		s.onHead()
	}
	return head, err
}

func (s *lockedDeletes) DeleteQueuedMessage(ctx context.Context, id string) (bool, error) {
	if s.failing {
		return false, errors.New("database is locked")
	}
	return s.memStore.DeleteQueuedMessage(ctx, id)
}

// The agent already has the prompt when its row cannot be deleted. Sending it
// again repeats work with side effects.
func TestDequeueFailureNeverResendsDeliveredMessage(t *testing.T) {
	ctx := t.Context()
	store := &lockedDeletes{memStore: &memStore{}, failing: true}
	for _, id := range []string{"first", "second"} {
		if err := store.EnqueueMessage(ctx, state.QueuedMessage{ID: id, Platform: "opencode", SessionID: "s1", Text: id}); err != nil {
			t.Fatal(err)
		}
	}
	sender, notes := &recSender{}, &notifyRec{}
	svc := New(store, sender, statusStub{ok: true}, notes.fn())
	assertSent := func(step string, want ...string) {
		t.Helper()
		if got := sender.messages(); !slices.Equal(got, want) {
			t.Fatalf("%s: sent %q, want %q", step, got, want)
		}
	}

	svc.Flush(ctx, "opencode", "s1")
	assertSent("first flush", "first")
	svc.Sweep(ctx)
	svc.Sweep(ctx)
	assertSent("sweeps while the delete fails", "first")
	svc.Flush(ctx, "opencode", "s1")
	assertSent("idle edge while the delete fails", "first")

	// The backend can reload while the row is still held in the database.
	svc = New(store, sender, statusStub{ok: true}, notes.fn()).WithDeliveryReceipts(svc.receipts)
	svc.Flush(ctx, "opencode", "s1")
	assertSent("flush after backend reload", "first")

	// Once the store recovers, the stale row goes and the queue moves on.
	store.failing = false
	before := notes.count()
	svc.Flush(ctx, "opencode", "s1")
	assertSent("flush after recovery", "first", "second")
	if rows, err := svc.List(ctx, "opencode", "s1"); err != nil || len(rows) != 0 {
		t.Fatalf("queue after recovery = %+v, %v", rows, err)
	}
	if notes.count() != before+2 {
		t.Fatalf("clients saw %d queue changes, want 2", notes.count()-before)
	}
	if len(svc.receipts.delivered) != 0 {
		t.Fatalf("delivered IDs retained: %v", svc.receipts.delivered)
	}
}

// Without a guard, a direct enqueue after the failed delete could chain a
// second prompt into the turn the first one started.
func TestDequeueFailureStillGuardsStartedTurn(t *testing.T) {
	ctx := t.Context()
	store := &lockedDeletes{memStore: &memStore{}, failing: true}
	sender := &recSender{}
	svc := New(store, sender, statusStub{ok: true}, nil)
	if err := svc.Enqueue(ctx, "opencode", false, platforms.SendMessageRequest{SessionID: "s1", Message: "first"}); err != nil {
		t.Fatal(err)
	}
	// The user clears the row, which leaves the queue empty mid-turn.
	store.failing = false
	rows, err := svc.List(ctx, "opencode", "s1")
	if err != nil || len(rows) != 1 {
		t.Fatalf("queue = %+v, %v", rows, err)
	}
	if removed, err := svc.Remove(ctx, "s1", rows[0].ID); err != nil || !removed {
		t.Fatalf("remove = %t, %v", removed, err)
	}
	if err := svc.Enqueue(ctx, "opencode", false, platforms.SendMessageRequest{SessionID: "s1", Message: "second"}); err != nil {
		t.Fatal(err)
	}
	if got := sender.messages(); !slices.Equal(got, []string{"first"}) {
		t.Fatalf("sent %q during the first turn", got)
	}
}

// Removal takes no session lock, so it can land between a drain reading the
// delivered head and checking whether to send it.
func TestRemovingDeliveredMessageDuringFlushNeverResendsIt(t *testing.T) {
	ctx := t.Context()
	store := &lockedDeletes{memStore: &memStore{}, failing: true}
	sender := &recSender{}
	svc := New(store, sender, statusStub{ok: true}, nil)
	if err := store.EnqueueMessage(ctx, state.QueuedMessage{ID: "first", Platform: "opencode", SessionID: "s1", Text: "first"}); err != nil {
		t.Fatal(err)
	}
	svc.Flush(ctx, "opencode", "s1")
	store.failing = false
	store.onHead = func() {
		store.onHead = nil
		if removed, err := svc.Remove(ctx, "s1", "first"); err != nil || !removed {
			t.Errorf("remove = %t, %v", removed, err)
		}
	}
	svc.Flush(ctx, "opencode", "s1")
	if got := sender.messages(); !slices.Equal(got, []string{"first"}) {
		t.Fatalf("sent %q, want one delivery", got)
	}
}

// A missed idle edge leaves recovery to the sweep once the turn has completed.
func TestSweepRetriesFailedDequeueWithoutResending(t *testing.T) {
	ctx := t.Context()
	store := &lockedDeletes{memStore: &memStore{}, failing: true}
	sender := &recSender{}
	status := &statusStub{ok: true, completed: true, messageID: "before", createdAt: 1}
	svc := New(store, sender, status, nil)
	if err := store.EnqueueMessage(ctx, state.QueuedMessage{ID: "first", Platform: "opencode", SessionID: "s1", Text: "first"}); err != nil {
		t.Fatal(err)
	}
	svc.Flush(ctx, "opencode", "s1")
	status.messageID, status.createdAt = "answer", 2
	svc.Sweep(ctx)
	store.failing = false
	svc.Sweep(ctx)
	if got := sender.messages(); !slices.Equal(got, []string{"first"}) {
		t.Fatalf("sent %q, want one delivery", got)
	}
	if rows, err := svc.List(ctx, "opencode", "s1"); err != nil || len(rows) != 0 {
		t.Fatalf("queue after recovery = %+v, %v", rows, err)
	}
}

type lockedBlocks struct {
	*memStore
	failing bool
}

func (s *lockedBlocks) BlockQueuedMessage(ctx context.Context, id, reason string) error {
	if s.failing {
		return errors.New("database is locked")
	}
	return s.memStore.BlockQueuedMessage(ctx, id, reason)
}

// The agent may have the prompt, so a row that could not be set aside must not
// be sent again either.
func TestBlockFailureNeverResendsAnUnconfirmedMessage(t *testing.T) {
	store := &lockedBlocks{memStore: &memStore{}, failing: true}
	if err := store.EnqueueMessage(t.Context(), state.QueuedMessage{ID: "maybe", Platform: "opencode", SessionID: "s1", Text: "maybe"}); err != nil {
		t.Fatal(err)
	}
	sender := &unconfirmedSender{}
	svc := New(store, sender, statusStub{ok: true}, (&notifyRec{}).fn())
	svc.Flush(t.Context(), "opencode", "s1")
	svc = New(store, sender, statusStub{ok: true}, (&notifyRec{}).fn()).WithDeliveryReceipts(svc.receipts)
	svc.Flush(t.Context(), "opencode", "s1")
	store.failing = false
	svc.Flush(t.Context(), "opencode", "s1")
	if len(sender.sent) != 1 {
		t.Fatalf("sent %q, want the message once", sender.sent)
	}
	if rows, err := svc.List(t.Context(), "opencode", "s1"); err != nil || len(rows) != 1 || !rows[0].Blocked {
		t.Fatalf("queue after recovery = %+v, %v", rows, err)
	}
}
