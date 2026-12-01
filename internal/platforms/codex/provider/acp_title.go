package codexprovider

import (
	"context"
	"fmt"
	"slices"
	"time"

	codexappserver "github.com/ocman/ocman/internal/platforms/codex/appserver"
)

// Poll independently of ACP output. The native thread may be visible long
// before the first reply. Stop and join before reconciliation may retry.
func (a *acpExecution) startTitleWrite(id string, turn *acpTurn) func() {
	if turn.title == "" || turn.command {
		return func() {}
	}
	ctx, cancel := context.WithTimeout(a.b.ctx, acpSeedTimeout)
	done := make(chan struct{})
	go func() {
		defer close(done)
		a.writeTitleWhenReady(ctx, id, turn)
	}()
	return func() {
		cancel()
		<-done
	}
}

func (a *acpExecution) writeTitleWhenReady(ctx context.Context, id string, turn *acpTurn) {
	native, _, err := a.b.conn(ctx)
	if err != nil {
		return
	}
	tick := time.NewTicker(25 * time.Millisecond)
	defer tick.Stop()
	for ctx.Err() == nil {
		items, err := native.ListItems(ctx, id)
		if err != nil && !acpHistoryPending(err) {
			return
		}
		if slices.ContainsFunc(items, func(entry codexappserver.ItemEntry) bool {
			return entry.Item.Type == codexappserver.ItemUserMessage
		}) {
			writeCtx, cancel := context.WithTimeout(ctx, time.Second)
			defer cancel()
			_ = turn.persistTitle(writeCtx, native, id) // reconciliation retries failures
			return
		}
		select {
		case <-tick.C:
		case <-ctx.Done():
			return
		}
	}
}

func (turn *acpTurn) persistTitle(ctx context.Context, native *codexappserver.Client, id string) error {
	if turn.title == "" {
		return nil
	}
	if err := native.SetThreadName(ctx, id, turn.title); err != nil {
		return fmt.Errorf("persisting Codex session title: %w", err)
	}
	turn.title = ""
	return nil
}
