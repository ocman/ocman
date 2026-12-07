package projectforge

import (
	"context"
	"testing"
	"time"
)

func TestRequestContextState(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if got := requestContextState(ctx); got != "canceled" {
		t.Errorf("state=%q", got)
	}
	ctx, cancel = context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
	defer cancel()
	if got := requestContextState(ctx); got != "deadline" {
		t.Errorf("state=%q", got)
	}
}
