package owned

import (
	"context"

	"github.com/ocman/ocman/internal/sessionplan"
)

func (a *Adapter) recordSessionPlan(ctx context.Context, nativeID string, change sessionplan.Change) error {
	if a.history == nil {
		return nil
	}
	instance, row, ok, err := a.observationTarget(ctx, nativeID)
	if !ok {
		return err
	}
	changed, err := a.history.RecordSessionPlan(ctx, instance.ID, row.ID, change)
	if err != nil || !changed {
		return err
	}
	a.lifecycle.mu.Lock()
	notify := a.lifecycle.sink.OnSessionPlanChanged
	a.lifecycle.mu.Unlock()
	if notify != nil {
		notify(string(a.ID()), row.ID)
	}
	return nil
}
