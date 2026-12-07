package server

import (
	"testing"

	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/platforms/identity"
	"github.com/ocman/ocman/internal/state"
	"github.com/ocman/ocman/internal/state/statetest"
)

func TestQuarantinedLocalQueueDoesNotPreventRecoveryReload(t *testing.T) {
	core := statetest.Open(t)
	pending := identity.PendingReference()
	if err := core.EnqueueMessage(t.Context(), state.QueuedMessage{ID: "held", Platform: "opencode", SessionID: pending, Text: "retained"}); err != nil {
		t.Fatal(err)
	}
	s := &Server{stateDB: core, registry: platforms.NewRegistry()}
	if idle, err := s.configIdle(t.Context()); err != nil || !idle {
		t.Fatalf("non-executable held queue blocked recovery: %v %v", idle, err)
	}
	queue, err := core.ListQueuedMessages(t.Context(), "opencode", pending)
	if err != nil || len(queue) != 1 || queue[0].ID != "held" {
		t.Fatalf("reload admission discarded held work: %+v %v", queue, err)
	}
}
