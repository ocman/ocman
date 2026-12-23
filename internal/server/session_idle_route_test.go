package server

import (
	"context"
	"testing"

	"github.com/ocman/ocman/internal/module"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/state"
)

// Adapters report an ended turn under their platform kind, while the queue,
// shares and Factory know the session by its connection.
func TestSessionIdleReachesConnectionConsumers(t *testing.T) {
	s, reg := newSessionsTestServer(t)
	eventConnection(t, reg, "cnx_sibling", "local", "sibling")
	expected := eventConnection(t, reg, "cnx_expected", "local", "exact")
	id := eventCatalogueRow(t, s, "local", "exact")

	var got module.SessionIdle
	s.bus().OnSessionIdle(func(_ context.Context, e module.SessionIdle) { got = e })
	s.onSessionIdle("claudecode", id)
	if got.Platform != "claudecode" || got.Route != "cnx_expected" || got.SessionID != id {
		t.Fatalf("idle event = %+v", got)
	}

	if key := s.idleQueueKey("claudecode", "cnx_expected", id); key != "cnx_expected" {
		t.Fatalf("queue key = %q", key)
	}
	// Rows queued before connections existed keep the kind; drain them first.
	if err := s.stateDB.EnqueueMessage(t.Context(), state.QueuedMessage{ID: "old", Platform: "claudecode", SessionID: id, Text: "older"}); err != nil {
		t.Fatal(err)
	}
	if key := s.idleQueueKey("claudecode", "cnx_expected", id); key != "claudecode" {
		t.Fatalf("legacy queue key = %q", key)
	}
	if p, ok := s.adapterForSession(t.Context(), "claudecode", id); !ok || p != platforms.Platform(expected) {
		t.Fatalf("legacy row resolved to %v, %v", p, ok)
	}
	for _, scope := range []string{"r-gone:claudecode", "cnx_gone"} {
		if _, ok := s.adapterForSession(t.Context(), scope, id); ok {
			t.Fatalf("%s fell back to a local connection", scope)
		}
	}
}
