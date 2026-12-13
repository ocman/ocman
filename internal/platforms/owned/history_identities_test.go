package owned

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/sessioncatalog"
)

// countingSource counts physical source checks, which cost a source query.
type countingSource struct {
	sourceReader
	checks int
}

func (s *countingSource) HistoryIdentity(ctx context.Context) (platforms.HistoryIdentity, error) {
	s.checks++
	return s.sourceReader.HistoryIdentity(ctx)
}

// An inventory of thousands of sessions ran a source check and a catalogue
// query per session, every catch-up. Both are now per inventory.
func TestHistoryInventoryChecksSourceOncePerInventory(t *testing.T) {
	a, p := historyFixture(t)
	p.entries, p.sequence = nil, map[string]int64{}
	for i := range 40 {
		id := fmt.Sprintf("native-%02d", i)
		p.entries = append(p.entries, db.HistoryEntry{ID: id, Version: "v"})
		p.sequence[id] = int64(i)
	}
	// Bind every identity first, as a steady-state catch-up would find them.
	if _, err := a.HistoryInventory(t.Context()); err != nil {
		t.Fatal(err)
	}
	counter := &countingSource{sourceReader: a.reader}
	a.reader = counter
	entries, err := a.HistoryInventory(t.Context())
	if err != nil || len(entries) != 40 {
		t.Fatalf("inventory: %d entries, %v", len(entries), err)
	}
	if counter.checks > 2 {
		t.Fatalf("inventory checked the source %d times for 40 sessions", counter.checks)
	}
	counter.checks = 0
	sequences, err := a.HistorySequences(t.Context())
	if err != nil || len(sequences) != 40 {
		t.Fatalf("sequences: %d, %v", len(sequences), err)
	}
	if counter.checks > 2 {
		t.Fatalf("sequences checked the source %d times for 40 sessions", counter.checks)
	}
	for _, entry := range entries {
		if !sessioncatalog.IsID(entry.ID) {
			t.Fatalf("inventory leaked a native ID: %+v", entry)
		}
		if _, ok := sequences[entry.ID]; !ok {
			t.Fatalf("sequences and inventory disagree on %s", entry.ID)
		}
	}
}

func TestHistoryInventoryBatchStillDiscoversUnknownSessions(t *testing.T) {
	a, p := historyFixture(t)
	if _, err := a.historyIdentity(t.Context(), "hidden-child"); err != nil {
		t.Fatal(err)
	}
	p.entries = []db.HistoryEntry{{ID: "hidden-child", Version: "a"}, {ID: "new-native", Version: "b"}}
	entries, err := a.HistoryInventory(t.Context())
	if err != nil || len(entries) != 2 {
		t.Fatalf("inventory: %+v %v", entries, err)
	}
	if _, err := a.store.FindBinding(t.Context(), a.binding("new-native")); err != nil {
		t.Fatalf("unknown session was not discovered: %v", err)
	}
}

func attachConfiguring(t *testing.T, a *Adapter, nativeID string) sessioncatalog.Session {
	t.Helper()
	row, _, err := a.store.Reserve(t.Context(), sessioncatalog.Reservation{OwnerID: "owner", Platform: "test", Directory: "/repo", Origin: sessioncatalog.Plugin, OriginID: "plugin", RequestKey: "configuring-" + nativeID, PayloadHash: strings.Repeat("a", 64)})
	if err != nil {
		t.Fatal(err)
	}
	row, err = a.store.Attach(t.Context(), row.ID, a.binding(nativeID))
	if err != nil || row.CreationState != sessioncatalog.Configuring {
		t.Fatalf("attach: %+v %v", row, err)
	}
	return row
}

// A creation abandoned while configuring deferred every catch-up forever, so
// a feed source re-read its whole inventory every 30 seconds.
func TestHistoryInventoryResolvesAbandonedConfiguringCreation(t *testing.T) {
	a, p := historyFixture(t)
	row := attachConfiguring(t, a, "hidden-child")
	p.entries = []db.HistoryEntry{{ID: "hidden-child", Version: "v"}}

	// A creation still configuring may yet complete: keep deferring it.
	entries, err := a.HistoryInventory(t.Context())
	var deferred *platforms.HistoryDeferred
	if !errors.As(err, &deferred) || deferred.Count != 1 || len(entries) != 0 {
		t.Fatalf("recent configuring creation: %+v %v", entries, err)
	}

	a.now = func() time.Time { return time.Now().Add(configuringAbandonedAfter + time.Minute) }
	entries, err = a.HistoryInventory(t.Context())
	if err != nil || len(entries) != 0 {
		t.Fatalf("abandoned configuring creation still blocks the inventory: %+v %v", entries, err)
	}
	failed, err := a.store.Get(t.Context(), row.ID)
	if err != nil || failed.CreationState != sessioncatalog.CreationFailed || failed.NativeID != "hidden-child" {
		t.Fatalf("abandoned creation not recorded as failed with its binding: %+v %v", failed, err)
	}
	sequences, err := a.HistorySequences(t.Context())
	if err != nil || len(sequences) != 0 {
		t.Fatalf("failed creation in sequences: %+v %v", sequences, err)
	}
	if seq, found, err := a.HistorySequence(t.Context(), row.ID); err != nil || found || seq != 0 {
		t.Fatalf("failed creation sequence: %d %v %v", seq, found, err)
	}
}

// The creator may complete or fail the binding between the inventory's
// lookup and the abandonment; the settled state wins over the stale row.
func TestAbandonedConfiguringCreationYieldsToConcurrentTransition(t *testing.T) {
	for _, tc := range []struct {
		name   string
		settle func(*Adapter, sessioncatalog.Session) error
		want   sessioncatalog.CreationState
	}{
		{name: "completed", want: sessioncatalog.Ready, settle: func(a *Adapter, row sessioncatalog.Session) error {
			_, err := a.store.Bind(t.Context(), row.ID, a.binding(row.NativeID))
			return err
		}},
		{name: "failed", want: sessioncatalog.CreationFailed, settle: func(a *Adapter, row sessioncatalog.Session) error {
			_, err := a.store.Fail(t.Context(), row.ID, "disposed")
			return err
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, _ := historyFixture(t)
			stale := attachConfiguring(t, a, "hidden-child")
			if err := tc.settle(a, stale); err != nil {
				t.Fatal(err)
			}
			a.now = func() time.Time { return time.Now().Add(configuringAbandonedAfter + time.Minute) }
			row, err := a.settledHistoryIdentity(t.Context(), stale)
			if err != nil || row.CreationState != tc.want {
				t.Fatalf("settled %+v %v, want %s", row, err, tc.want)
			}
		})
	}
	a, _ := historyFixture(t)
	if _, err := a.settledHistoryIdentity(t.Context(), sessioncatalog.Session{CreationState: sessioncatalog.Creating}); !errors.Is(err, sessioncatalog.ErrCreating) {
		t.Fatalf("creating identity: %v", err)
	}
}

func TestHistoryInventoryOmitsFailedCreationWithBinding(t *testing.T) {
	a, p := historyFixture(t)
	row := attachConfiguring(t, a, "hidden-child")
	if _, err := a.store.Fail(t.Context(), row.ID, "disposed"); err != nil {
		t.Fatal(err)
	}
	p.entries = []db.HistoryEntry{{ID: "hidden-child", Version: "v"}, {ID: "other", Version: "v"}}
	entries, err := a.HistoryInventory(t.Context())
	if err != nil || len(entries) != 1 || entries[0].ID == row.ID {
		t.Fatalf("failed creation deferred or listed: %+v %v", entries, err)
	}
	if _, err := a.historyIdentity(t.Context(), "hidden-child"); err != nil {
		t.Fatalf("failed creation identity: %v", err)
	}
}
