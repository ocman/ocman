package acpexecution

import (
	"context"
	"errors"
	"testing"
)

func TestSessionGateForgetsReleasedSessions(t *testing.T) {
	var g sessionGate
	release, err := g.acquire(t.Context(), "a")
	if err != nil {
		t.Fatal(err)
	}
	other, err := g.acquire(t.Context(), "b")
	if err != nil {
		t.Fatalf("another session waited: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := g.acquire(ctx, "a"); !errors.Is(err, context.Canceled) {
		t.Fatalf("held session = %v", err)
	}
	release()
	other()
	if len(g.held) != 0 {
		t.Fatalf("gate kept %d released sessions", len(g.held))
	}
}
