package owned

import (
	"context"
	"time"

	"github.com/google/uuid"
	log "github.com/sirupsen/logrus"

	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/statev2"
)

const helperUsageTimeout = 5 * time.Second

// SupportsToolFreeHelper reports whether the integration can guarantee it.
func (a *Adapter) SupportsToolFreeHelper() bool {
	_, ok := a.native.(platforms.ToolFreeHelper)
	return ok
}

// RunToolFreeHelper runs the integration's helper and records what it cost,
// also when it failed or was stopped.
func (a *Adapter) RunToolFreeHelper(ctx context.Context, req platforms.ToolFreeHelperRequest) (*platforms.ToolFreeHelperResult, error) {
	helper, ok := a.native.(platforms.ToolFreeHelper)
	if !ok {
		return nil, platforms.ErrUnsupported
	}
	// Retained history stays readable after its account or server was replaced,
	// but only the source that holds the conversation may get to see it.
	if _, err := a.nativeID(ctx, req.SessionID); err != nil {
		return nil, err
	}
	started := time.Now()
	result, err := helper.RunToolFreeHelper(ctx, req)
	if result != nil {
		a.recordHelperUsage(ctx, req, result, started)
	}
	return result, err
}

func (a *Adapter) CleanToolFreeHelper(ctx context.Context, id string) error {
	helper, ok := a.native.(platforms.ToolFreeHelper)
	if !ok {
		return platforms.ErrUnsupported
	}
	return helper.CleanToolFreeHelper(ctx, id)
}

// recordHelperUsage never fails the answer: accounting is best effort.
func (a *Adapter) recordHelperUsage(ctx context.Context, req platforms.ToolFreeHelperRequest, result *platforms.ToolFreeHelperResult, started time.Time) {
	suffix, ok := platforms.HelperIDSuffix(req.ID)
	id, err := uuid.Parse(suffix)
	if !ok || err != nil {
		return
	}
	// History treats any other ID shape as a session that still needs one.
	record := statev2.HelperUsage{ID: "ocm_" + id.String(), SessionID: req.SessionID, Directory: req.Directory,
		StartedAt: started.UnixMilli(), CompletedAt: time.Now().UnixMilli()}
	for _, u := range result.Usage {
		if u.Cost == 0 && u.TokensInput+u.TokensOutput+u.TokensReasoning+u.TokensCacheRead+u.TokensCacheWrite == 0 {
			continue
		}
		record.Models = append(record.Models, statev2.HelperModelUsage{Provider: u.Provider, Model: u.Model, Cost: u.Cost,
			Input: u.TokensInput, Output: u.TokensOutput, Reasoning: u.TokensReasoning, CacheRead: u.TokensCacheRead, CacheWrite: u.TokensCacheWrite})
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), helperUsageTimeout)
	defer cancel()
	if err := a.history.RecordHelperUsage(ctx, a.owner, record); err != nil {
		log.WithContext(ctx).WithError(err).WithFields(log.Fields{"session_id": req.SessionID, "helper_session_id": req.ID}).Warn("recording helper usage")
	}
}
