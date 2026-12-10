package owned

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/conversationingest"
	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/statev2"
)

func TestOpeningConversationRepairsUnimportedHistory(t *testing.T) {
	a, p := historyFixture(t)
	single := &sequencePlatform{historyPlatform: p}
	a.native = single
	initial := p.snapshot.Session
	initial.ParentID = ""
	p.snapshot.Session = initial
	id := ingest(t, a, &db.HistorySnapshot{Session: initial})
	// Creation published a readable header. No messages or ingestion receipt
	// landed because the live update was missed.
	calls := 0
	a.BindStoredHistory(platforms.StoredHistoryHooks{Refresh: func(ctx context.Context, requested string) error {
		calls++
		if requested != id {
			t.Fatalf("refreshed the wrong session: %s", requested)
		}
		if calls != 2 {
			if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) > time.Second {
				t.Errorf("browser read inherited the background refresh deadline: %v", deadline)
			}
			return context.DeadlineExceeded
		}
		snapshot, err := a.HistorySnapshot(ctx, id)
		if err != nil {
			return err
		}
		batch, _, err := conversationingest.Normalize(statev2.Key{InstanceID: "source", SessionID: id}, snapshot)
		if err != nil {
			return err
		}
		batch.ExpectedRevision = 1
		batch.Source = &statev2.SourceUpdate{State: map[string]string{"read-ready/" + id: "seq:7"}}
		_, err = a.history.Commit(ctx, batch)
		return err
	}})
	if detail, err := a.Session(t.Context(), id, 30, 0); !errors.Is(err, platforms.ErrHistorySyncing) || detail != nil {
		t.Fatalf("stale empty history must be retryable, got %v, %v", detail, err)
	}
	for range 2 { // The retry repairs history; reopening current history does not refresh again.
		detail, err := a.Session(t.Context(), id, 30, 0)
		if err != nil || len(detail.Messages) != 1 || detail.Messages[0].ID != "native-message" {
			t.Fatalf("opening without a send did not load older messages: %+v %v", detail, err)
		}
	}
	if calls != 2 {
		t.Fatalf("ran %d repairs, want 2", calls)
	}
	p.sequence["hidden-child"]++
	before := len(single.lookups)
	if _, err := a.Session(t.Context(), id, 30, 1); err != nil || len(single.lookups) != before {
		t.Fatalf("paging checked source freshness: %v %v", single.lookups, err)
	}
	if detail, err := a.Session(t.Context(), id, 30, 0); err != nil || len(detail.Messages) != 1 || calls != 3 {
		t.Fatalf("failed repair hid existing history: %+v %v, repairs=%d", detail, err, calls)
	}
}
