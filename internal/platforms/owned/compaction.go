package owned

import (
	"context"

	"github.com/ocman/ocman/internal/sessioncompaction"
)

func (a *Adapter) recordCompaction(ctx context.Context, nativeID string, patch sessioncompaction.Patch) error {
	if a.history == nil {
		return nil
	}
	instance, row, ok, err := a.observationTarget(ctx, nativeID)
	if !ok {
		return err
	}
	return a.history.RecordCompaction(ctx, instance.ID, row.ID, patch)
}
