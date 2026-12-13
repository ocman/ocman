package owned

import (
	"context"

	"github.com/ocman/ocman/internal/sessionplan"
)

func (a *Adapter) recordSessionPlan(ctx context.Context, nativeID string, change sessionplan.Change) error {
	if a.history == nil {
		return nil
	}
	instance, err := a.history.FindInstance(ctx, a.owner, a.source.Platform, a.source.SourceKey)
	if err != nil {
		return err
	}
	changed, err := a.history.RecordSessionPlan(ctx, instance.ID, nativeID, change)
	if err != nil || !changed {
		return err
	}
	// Do not block the provider watcher if a newly created session hasn't
	// acquired its public ID yet. Its first panel read sees the stored plan.
	row, err := a.store.FindBinding(ctx, a.binding(nativeID))
	if err == nil && !row.Purged {
		a.lifecycle.mu.Lock()
		notify := a.lifecycle.sink.OnSessionPlanChanged
		a.lifecycle.mu.Unlock()
		if notify != nil {
			notify(string(a.ID()), row.ID)
		}
	}
	return nil
}
