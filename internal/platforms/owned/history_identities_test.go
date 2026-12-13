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

// A creation stuck configuring deferred every catch-up forever, so a feed
// source re-read its whole inventory every 30 seconds. After a day it stops
// deferring the inventory but stays configuring, so the original request key
// can still recover the native session it created.
func TestHistoryInventoryStopsDeferringStaleConfiguringCreation(t *testing.T) {
	a, p := historyFixture(t)
	row := attachConfiguring(t, a, "hidden-child")
	p.entries = []db.HistoryEntry{{ID: "hidden-child", Version: "v"}}

	// A creation still configuring may yet complete: keep deferring it.
	entries, err := a.HistoryInventory(t.Context())
	var deferred *platforms.HistoryDeferred
	if !errors.As(err, &deferred) || deferred.Count != 1 || len(entries) != 0 {
		t.Fatalf("recent configuring creation: %+v %v", entries, err)
	}

	a.now = func() time.Time { return time.Now().Add(configuringStaleAfter + time.Minute) }
	entries, err = a.HistoryInventory(t.Context())
	if err != nil || len(entries) != 0 {
		t.Fatalf("stale configuring creation still blocks the inventory: %+v %v", entries, err)
	}
	sequences, err := a.HistorySequences(t.Context())
	if err != nil || len(sequences) != 0 {
		t.Fatalf("stale configuring creation in sequences: %+v %v", sequences, err)
	}
	kept, err := a.store.Get(t.Context(), row.ID)
	if err != nil || kept.CreationState != sessioncatalog.Configuring || kept.NativeID != "hidden-child" {
		t.Fatalf("history changed the creation outcome: %+v %v", kept, err)
	}
}

type plannedHistoryNative struct{ *plannedNative }

func (p plannedHistoryNative) HistoryInventory(context.Context) ([]db.HistoryEntry, error) {
	entries := make([]db.HistoryEntry, 0, len(p.rows))
	for _, row := range p.rows {
		entries = append(entries, db.HistoryEntry{ID: row.ID, Version: "v"})
	}
	return entries, nil
}

func (p plannedHistoryNative) HistorySnapshot(_ context.Context, id string) (*db.HistorySnapshot, error) {
	return &db.HistorySnapshot{Session: db.Session{ID: id, Directory: "/repo"}, Messages: []db.Message{}, Parts: []db.Part{}}, nil
}

// OpenCode can commit a planned creation whose response is lost. A catch-up
// a day later must leave the same-key retry able to finish that session.
func TestStaleCatchUpPreservesSameKeyCreationRecovery(t *testing.T) {
	a, native, _ := fixture(t)
	p := &plannedNative{nativePlatform: native, loseResponse: true}
	native.rows = nil
	a.native = plannedHistoryNative{p}
	req := platforms.CreateSessionRequest{Directory: "/repo", Creation: &platforms.CreationIdentity{Origin: "user", RequestKey: "lost-response"}}
	if _, err := a.CreateSession(t.Context(), req); err == nil {
		t.Fatal("lost create response reported success")
	}

	a.now = func() time.Time { return time.Now().Add(configuringStaleAfter + time.Minute) }
	if entries, err := a.HistoryInventory(t.Context()); err != nil || len(entries) != 0 {
		t.Fatalf("delayed catch-up: %+v %v", entries, err)
	}

	p.loseResponse = false
	recovered, err := a.CreateSession(t.Context(), req)
	if err != nil || recovered.Replayed || p.creates != 1 {
		t.Fatalf("same-key recovery after catch-up: %+v creates=%d %v", recovered, p.creates, err)
	}
	if err := a.CommitCreation(t.Context(), recovered.ID); err != nil {
		t.Fatal(err)
	}
	entries, err := a.HistoryInventory(t.Context())
	if err != nil || len(entries) != 1 || entries[0].ID != recovered.ID {
		t.Fatalf("recovered session missing from history: %+v %v", entries, err)
	}
}

func TestSettledHistoryIdentityHidesOnlySettledOrStaleRows(t *testing.T) {
	a, _ := historyFixture(t)
	now := time.Now()
	a.now = func() time.Time { return now }
	for _, tc := range []struct {
		row    sessioncatalog.Session
		defers bool
		hidden bool
	}{
		{row: sessioncatalog.Session{CreationState: sessioncatalog.Ready}},
		{row: sessioncatalog.Session{CreationState: sessioncatalog.Creating, UpdatedAt: now.Add(-48 * time.Hour).UnixMilli()}, defers: true},
		{row: sessioncatalog.Session{CreationState: sessioncatalog.Configuring, UpdatedAt: now.UnixMilli()}, defers: true},
		{row: sessioncatalog.Session{CreationState: sessioncatalog.Configuring, UpdatedAt: now.Add(-configuringStaleAfter).UnixMilli()}, hidden: true},
		{row: sessioncatalog.Session{CreationState: sessioncatalog.CreationFailed}, hidden: true},
	} {
		row, err := a.settledHistoryIdentity(tc.row)
		if errors.Is(err, sessioncatalog.ErrCreating) != tc.defers || (err == nil && historyHidden(row) != tc.hidden) {
			t.Errorf("%s updated %d: err=%v hidden=%v", tc.row.CreationState, tc.row.UpdatedAt, err, historyHidden(row))
		}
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
