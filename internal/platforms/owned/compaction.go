package owned

import (
	"context"

	"github.com/ocman/ocman/internal/sessioncompaction"
)

func (a *Adapter) recordCompaction(ctx context.Context, nativeID string, patch sessioncompaction.Patch) error {
	if a.history == nil {
		return nil
	}
	instance, err := a.history.FindInstance(ctx, a.owner, a.source.Platform, a.source.SourceKey)
	if err != nil {
		return err
	}
	return a.history.RecordCompaction(ctx, instance.ID, nativeID, patch)
}
