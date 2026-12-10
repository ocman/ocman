package conversationingest

import (
	"context"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/db"
)

// repair runs one prepare/execute pass synchronously, as a source worker's
// loop would after an invalidation.
func (w *sourceWorker) repair(ctx context.Context, dirty map[string]bool) error {
	p, err := w.prepare(ctx, dirty)
	if err != nil {
		return err
	}
	return w.execute(ctx, p, nil)
}

type slowInventory struct{ *fakeHistory }

func (s slowInventory) HistoryInventory(ctx context.Context) ([]db.HistoryEntry, error) {
	// Inventory is source-wide and may exceed the single-session budget.
	select {
	case <-time.After(25 * time.Millisecond):
		return s.fakeHistory.HistoryInventory(ctx)
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func TestRepairInventoryCanOutlastTranscriptBudget(t *testing.T) {
	f := fakeSource("slow-inventory")
	m, store := testImporter(t, f)
	m.deps.ReadTimeout = 5 * time.Millisecond
	w := m.workers[0]
	w.source.Reader = slowInventory{f}
	repair(t, w, nil)
	importText(t, store, sourceKey(f.key))
}

func TestVerificationResumesAfterInterruptedPass(t *testing.T) {
	f := fakeSource("interrupted")
	m, _ := testImporter(t, f)
	w := m.workers[0]
	repair(t, w, nil)
	f.entries = append(f.entries, db.HistoryEntry{ID: "second", Version: "v1"})
	f.snapshots["second"] = &db.HistorySnapshot{Session: db.Session{ID: "second"}, Version: "v1"}
	w.verifiedAt = time.Time{}
	p, err := w.prepare(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	f.afterSnapshot = func() {
		if f.reads == 3 {
			cancel() // first verification committed; second did not finish
		}
	}
	defer cancel()
	if err := w.execute(ctx, p, nil); err == nil || !w.verifiedAt.IsZero() {
		t.Fatalf("interrupted verification was marked complete: %v", err)
	}
	repair(t, w, nil)
	if f.reads != 4 || w.verifiedAt.IsZero() {
		t.Fatalf("verification did not resume at the remaining session: %d reads, verified at %v", f.reads, w.verifiedAt)
	}
}

func TestSourceWideRepairRetriesOnlyUnfinishedSessions(t *testing.T) {
	f := bulkHistory(2)
	m, _ := testImporter(t, f)
	w := m.workers[0]
	w.journaled = true
	m.Notify(f.key, "")
	m.Notify(f.key, "session-0")
	second := f.snapshots["session-1"]
	delete(f.snapshots, "session-1") // fail normalization after session-0 commits
	if err := w.sweepChecked(t.Context()); err == nil {
		t.Fatal("incomplete repair succeeded")
	}
	f.snapshots["session-1"] = second
	if err := w.sweepChecked(t.Context()); err != nil || f.reads != 3 {
		t.Fatalf("repair did not resume: %d reads, %v", f.reads, err)
	}
	// An independent request must not reuse the previous repair's progress.
	m.Notify(f.key, "")
	if err := w.sweepChecked(t.Context()); err != nil || f.reads != 5 {
		t.Fatalf("new request did not start a fresh repair: %d reads, %v", f.reads, err)
	}
}

func TestSourceWideRepairKeepsInvalidationArrivingDuringRead(t *testing.T) {
	f := bulkHistory(2)
	m, _ := testImporter(t, f)
	w := m.workers[0]
	m.Notify(f.key, "")
	m.Notify(f.key, "session-0")
	f.afterSnapshot = func() {
		if f.reads == 1 {
			m.Notify(f.key, "session-0")
		}
	}
	second := f.snapshots["session-1"]
	delete(f.snapshots, "session-1")
	if err := w.sweepChecked(t.Context()); err == nil {
		t.Fatal("incomplete repair succeeded")
	}
	f.snapshots["session-1"] = second
	if err := w.sweepChecked(t.Context()); err != nil || f.reads != 4 {
		t.Fatalf("repair lost a newer invalidation: %d reads, %v", f.reads, err)
	}
}

type splitFeedInventory struct {
	*fakeFeed
	t            *testing.T
	sequenceDone <-chan struct{}
}

func (s *splitFeedInventory) HistorySequences(ctx context.Context) (map[string]int64, error) {
	s.sequenceDone = ctx.Done()
	return s.fakeFeed.HistorySequences(ctx)
}

func (s *splitFeedInventory) HistoryInventory(ctx context.Context) ([]db.HistoryEntry, error) {
	select {
	case <-s.sequenceDone:
	default:
		s.t.Fatal("sequence listing budget still active during inventory")
	}
	if ctx.Err() != nil {
		s.t.Fatal("inventory reused the expired sequence listing budget")
	}
	return s.fakeFeed.HistoryInventory(ctx)
}

func TestFeedInventoryDoesNotShareSequenceListingDeadline(t *testing.T) {
	f := newFakeFeed()
	w, store := feedImporter(t, f)
	source := &splitFeedInventory{fakeFeed: f, t: t}
	w.feed, w.source.Reader = source, source
	w.drainFeed(t.Context())
	importText(t, store, feedKey(w))
}
