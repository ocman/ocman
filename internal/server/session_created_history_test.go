package server

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/conversationingest"
	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/sessionsvc"
	"github.com/ocman/ocman/internal/statev2/statev2test"
)

// readRecorder is a history source that reports each session read.
type readRecorder struct {
	source string
	ids    []string
	read   chan string
}

func (r *readRecorder) HistoryIdentity(context.Context) (platforms.HistoryIdentity, error) {
	return platforms.HistoryIdentity{Platform: "claudecode", SourceKey: r.source}, nil
}
func (r *readRecorder) HistoryInventory(context.Context) ([]db.HistoryEntry, error) {
	var out []db.HistoryEntry
	for _, id := range r.ids {
		out = append(out, db.HistoryEntry{ID: id, Version: "v1"})
	}
	return out, nil
}
func (r *readRecorder) HistorySnapshot(_ context.Context, id string) (*db.HistorySnapshot, error) {
	r.read <- id
	return &db.HistorySnapshot{Session: db.Session{ID: id}, Version: "v1", Messages: []db.Message{}, Parts: []db.Part{}}, nil
}

// The creation event names no platform. Its history hint went to every source,
// and those not owning the session failed to read it.
func TestCreatedSessionHistoryHintReachesOnlyItsOwner(t *testing.T) {
	s, reg := newSessionsTestServer(t)
	eventConnection(t, reg, "cnx_work", "local", "source")
	eventConnection(t, reg, "cnx_sibling", "local", "sibling")
	id := eventCatalogueRow(t, s, "local", "source")
	owner := &readRecorder{source: "source", ids: []string{id}, read: make(chan string, 64)}
	sibling := &readRecorder{source: "sibling", ids: []string{id, "marker", "remote-session"}, read: make(chan string, 64)}
	s.historyIngest = conversationingest.NewModule(conversationingest.Deps{Store: statev2test.Open(t), OwnerID: "local",
		PollInterval: time.Hour, Debounce: time.Millisecond, BackfillDutyPercent: 100,
		Sources: []conversationingest.Source{{AdapterID: "cnx_work", Reader: owner}, {AdapterID: "cnx_sibling", Reader: sibling}}})
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { s.historyIngest.Run(ctx); close(done) }()
	defer func() { cancel(); <-done }()
	next := func(r *readRecorder) (string, error) {
		select {
		case got := <-r.read:
			return got, nil
		case <-time.After(10 * time.Second):
			return "", errors.New("no read")
		}
	}
	// Initial imports.
	for _, r := range []*readRecorder{owner, sibling, sibling, sibling} {
		if _, err := next(r); err != nil {
			t.Fatal(err)
		}
	}
	s.broadcastSessionCreated(sessionsvc.CreatedSession{ID: id, Platform: "cnx_work"})
	if got, err := next(owner); err != nil || got != id {
		t.Fatalf("owner read %q %v", got, err)
	}
	// A session created on a remote may have no catalogue row here.
	s.broadcastSessionCreated(sessionsvc.CreatedSession{ID: "remote-session", Platform: "r-remote:cnx_work"})
	// Two later passes flush any hint the sibling received before them.
	for range 2 {
		s.historyIngest.Observe("cnx_sibling", "marker")
		if got, err := next(sibling); err != nil || got != "marker" {
			t.Fatalf("sibling source was asked to read %q %v", got, err)
		}
	}
}
