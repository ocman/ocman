package owned

import (
	"context"

	"github.com/ocman/ocman/internal/sessionfailure"
)

func (a *Adapter) recordTurnFailure(ctx context.Context, _ string, f sessionfailure.Failure) error {
	row, err := a.historyIdentity(ctx, f.SessionID)
	if err != nil || historyHidden(row) {
		return err
	}
	f.SessionID = row.ID
	a.lifecycle.mu.Lock()
	record := a.lifecycle.sink.OnTurnFailure
	a.lifecycle.mu.Unlock()
	if record != nil {
		return record(ctx, string(a.ID()), f)
	}
	return nil
}
