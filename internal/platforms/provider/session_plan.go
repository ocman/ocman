package provider

import (
	"context"
	"encoding/json"
	"time"

	"github.com/ocman/ocman/internal/providerprotocol"
	"github.com/ocman/ocman/internal/sessionplan"
)

func (a *Adapter) observeSessionPlan(seq uint64, event providerprotocol.Event, record func(context.Context, string, sessionplan.Change) error) error {
	var p providerprotocol.SessionPlanEvent
	if record != nil && json.Unmarshal(event.Properties, &p) == nil && p.SessionID != "" && p.Plan.ID != "" && p.ObservedAt > 0 {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := record(ctx, p.SessionID, p.Change); err != nil {
			return a.observationError(event.Type, p.SessionID, err)
		}
	}
	a.mu.Lock()
	a.seq = seq
	a.mu.Unlock()
	return nil
}
