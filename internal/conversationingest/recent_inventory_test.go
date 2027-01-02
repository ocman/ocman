package conversationingest

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/statev2"
)

type recentHistory struct {
	*fakeHistory
	recent   []db.HistoryEntry
	complete bool
	err      error
	calls    int
}

func (r *recentHistory) HistoryRecentInventory(context.Context) ([]db.HistoryEntry, bool, error) {
	r.calls++
	return slices.Clone(r.recent), r.complete, r.err
}

func recentImporter(t *testing.T) (*recentHistory, *Module, *statev2.DB) {
	t.Helper()
	f := fakeSource("recent")
	m, store := testImporter(t, f)
	r := &recentHistory{fakeHistory: f, recent: slices.Clone(f.entries)}
	m.workers[0].source.Reader = r
	repair(t, m.workers[0], nil)
	return r, m, store
}

func TestRoutinePassUsesRecentInventory(t *testing.T) {
	r, m, store := recentImporter(t)
	w := m.workers[0]
	r.recent[0].Version = "v2"
	r.snapshots["session"] = historySnapshot("changed")
	r.snapshots["session"].Version = "v2"
	repair(t, w, nil)
	if text, _ := importText(t, store, sourceKey("recent")); text != "changed" || r.inventories != 0 || r.calls != 2 {
		t.Fatalf("text %q after %d complete and %d recent inventories", text, r.inventories, r.calls)
	}
	// An explicit repair has to notice what a recent inventory cannot.
	repair(t, w, map[string]bool{"": true})
	if r.inventories != 1 || r.calls != 2 {
		t.Fatalf("repair used %d complete and %d recent inventories", r.inventories, r.calls)
	}
}

// A repair checkpoints the sessions it read. One deleted before the retry is
// still in the recent inventory, so only a complete one can notice it.
func TestInterruptedRepairRetriesWithCompleteInventory(t *testing.T) {
	r, m, store := recentImporter(t)
	w := m.workers[0]
	addSession(r.fakeHistory, "second", "v1", "second")
	r.recent = slices.Clone(r.entries)
	repair(t, w, nil)
	second := r.snapshots["second"]
	delete(r.snapshots, "second")
	if err := w.repair(t.Context(), map[string]bool{"": true}); err == nil || !w.repairing {
		t.Fatalf("repair was not interrupted: %v", err)
	}
	r.snapshots["second"] = second
	r.entries = r.entries[1:] // "session", already checkpointed
	before := r.inventories
	repair(t, w, nil)
	stored, err := store.SessionState(t.Context(), sourceKey("recent"))
	if err != nil || !stored.SourceDeleted || r.inventories != before+1 || w.repairing {
		t.Fatalf("retry kept a deleted session: %+v %v after %d complete inventories", stored, err, r.inventories-before)
	}
}

func TestRecentInventoryNeverProvesAbsence(t *testing.T) {
	r, m, store := recentImporter(t)
	w := m.workers[0]
	deleted := func() bool {
		t.Helper()
		stored, err := store.SessionState(t.Context(), sourceKey("recent"))
		if err != nil {
			t.Fatal(err)
		}
		return stored.SourceDeleted
	}
	r.recent = nil
	repair(t, w, nil)
	if deleted() || r.inventories != 1 {
		t.Fatalf("partial list deleted a session: %v after %d complete inventories", deleted(), r.inventories)
	}
	r.err = &platforms.HistoryDeferred{Count: 1}
	if err := w.repair(t.Context(), nil); err != nil || deleted() || r.inventories != 1 {
		t.Fatalf("deferred list: %v, deleted %v, %d complete inventories", err, deleted(), r.inventories)
	}
	r.err, r.entries = nil, nil
	repair(t, w, nil)
	if !deleted() || r.inventories != 2 {
		t.Fatalf("confirmed removal not stored after %d complete inventories", r.inventories)
	}
	repair(t, w, nil)
	if r.inventories != 2 {
		t.Fatal("a stored removal was confirmed again")
	}
}

func TestCompleteRecentInventoryNeedsNoSecondListing(t *testing.T) {
	r, m, store := recentImporter(t)
	r.recent, r.complete = nil, true
	repair(t, m.workers[0], nil)
	stored, err := store.SessionState(t.Context(), sourceKey("recent"))
	if err != nil || !stored.SourceDeleted || r.inventories != 0 {
		t.Fatalf("deleted %v after %d extra inventories, %v", stored.SourceDeleted, r.inventories, err)
	}
}

func TestRequestedSessionIsMissingOnlyAfterCompleteInventory(t *testing.T) {
	r, m, _ := recentImporter(t)
	w := m.workers[0]
	ticket := m.nextReadTicket("recent", "gone")
	repair(t, w, nil)
	if got := m.readMissing[[2]string{"recent", "gone"}]; got != ticket || r.inventories != 1 {
		t.Fatalf("missing ticket %d, want %d, after %d complete inventories", got, ticket, r.inventories)
	}
	repair(t, w, nil)
	if r.inventories != 1 {
		t.Fatal("an answered request kept forcing complete inventories")
	}
}

func TestRecentInventoryErrors(t *testing.T) {
	r, m, _ := recentImporter(t)
	r.err = errors.New("offline")
	if err := m.workers[0].repair(t.Context(), nil); !errors.Is(err, r.err) || r.inventories != 0 {
		t.Fatalf("failed recent inventory: %v", err)
	}
	r.err = platforms.ErrUnsupported
	repair(t, m.workers[0], nil)
	if r.inventories != 1 {
		t.Fatal("unsupported recent inventory did not fall back")
	}
}
