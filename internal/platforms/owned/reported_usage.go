package owned

import (
	"context"
	"errors"

	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/sessionusage"
	"github.com/ocman/ocman/internal/statev2"
)

func (a *Adapter) recordReportedUsage(ctx context.Context, nativeID string, usage sessionusage.ReportedUsage) error {
	if a.history == nil {
		return nil
	}
	target, ok, err := a.observationTarget(ctx, nativeID)
	if !ok {
		return err
	}
	return a.history.RecordReportedUsage(ctx, target.instance, target.session, usage)
}

// addSessionObservations reads only the authorized physical source bound to this session.
func (a *Adapter) addSessionObservations(ctx context.Context, id string, info *platforms.SessionInfo, panelErr error) (*platforms.SessionInfo, error) {
	if a.history == nil || panelErr != nil && !errors.Is(panelErr, platforms.ErrUnsupported) {
		return info, panelErr
	}
	row, err := a.storedIdentity(ctx, id)
	if err != nil {
		return nil, err
	}
	instance, err := a.history.FindInstance(ctx, a.owner, row.Platform, row.SourceKey)
	if errors.Is(err, statev2.ErrNotFound) {
		return info, panelErr
	}
	if err != nil {
		return nil, err
	}
	usage, err := a.history.ReportedUsage(ctx, instance.ID, row.ID)
	if err != nil {
		return nil, err
	}
	plans, err := a.history.SessionPlans(ctx, instance.ID, row.ID)
	if err != nil {
		return nil, err
	}
	if usage == nil && len(plans) == 0 {
		return info, panelErr
	}
	if info == nil {
		info = &platforms.SessionInfo{SessionID: id}
	}
	if usage != nil {
		info.Context.Tokens, info.Context.Limit = usage.Used, usage.Size
		info.ReportedCost = usage.Cost
	}
	info.Plans = plans
	return info, nil
}
