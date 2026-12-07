package module

import (
	"context"
	"testing"
	"time"
)

func TestEveryRunsImmediatelyAndStopsWithContext(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	calls := 0
	Every(ctx, "test", time.Hour, func(context.Context) {
		calls++
		cancel()
	})
	if calls != 1 {
		t.Fatalf("calls = %d, want one immediate pass", calls)
	}
}
