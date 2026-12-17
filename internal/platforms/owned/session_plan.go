package owned

import (
	"context"

	"github.com/ocman/ocman/internal/sessionplan"
)

func (a *Adapter) recordSessionPlan(ctx context.Context, nativeID string, change sessionplan.Change) error {
	if a.history == nil {
		return nil
	}
	target, ok, err := a.observationTarget(ctx, nativeID)
	if !ok {
		return err
	}
	changed, err := a.history.RecordSessionPlan(ctx, target.instance, target.session, change)
	// An unpublished session's first panel read sees the stored plan.
	if err != nil || !changed || !target.published {
		return err
	}
	a.lifecycle.mu.Lock()
	notify := a.lifecycle.sink.OnSessionPlanChanged
	a.lifecycle.mu.Unlock()
	if notify != nil {
		notify(string(a.ID()), target.session)
	}
	return nil
}
