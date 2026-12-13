package acpexec

import (
	"bytes"
	"context"
	"encoding/json"
	"time"

	acp "github.com/coder/acp-go-sdk"
	"github.com/ocman/ocman/internal/providerprotocol"
	"github.com/ocman/ocman/internal/sessionplan"
)

// The pinned SDK uses "id" for identified plans; the stable wire uses
// "planId". Decode both here without advertising older file-only plans.
func (w *wire) handlePlan(ctx context.Context, raw json.RawMessage) (bool, error) {
	if w.callbacks.handlers.Plan == nil || !bytes.Contains(raw, []byte(`"plan`)) {
		return false, nil
	}
	var p struct {
		SessionID string `json:"sessionId"`
		Update    struct {
			Kind    string              `json:"sessionUpdate"`
			PlanID  string              `json:"planId"`
			ID      string              `json:"id"`
			Entries []sessionplan.Entry `json:"entries"`
			Plan    struct {
				PlanID  string              `json:"planId"`
				ID      string              `json:"id"`
				Kind    string              `json:"type"`
				Entries []sessionplan.Entry `json:"entries"`
				Content string              `json:"content"`
			} `json:"plan"`
		} `json:"update"`
	}
	if json.Unmarshal(raw, &p) != nil {
		return false, nil
	}
	u := p.Update
	c := sessionplan.Change{ObservedAt: time.Now().UnixNano()}
	switch u.Kind {
	case "plan":
		// Separate namespace: an identified plan can use any string ID.
		c.Plan = sessionplan.Plan{ID: "legacy", Kind: "items", Entries: u.Entries}
	case "plan_update":
		id := planID(u.Plan.PlanID, u.Plan.ID)
		if id == "" || (u.Plan.Kind != "items" && u.Plan.Kind != "markdown") {
			return true, nil
		}
		c.Plan = sessionplan.Plan{ID: "id:" + id, Kind: u.Plan.Kind, Entries: u.Plan.Entries, Markdown: u.Plan.Content}
	case "plan_removed":
		id := planID(u.PlanID, u.ID)
		if id == "" {
			return true, nil
		}
		c.Plan.ID, c.Removed = "id:"+id, true
	default:
		return false, nil
	}
	if p.SessionID == "" || len(c.Plan.ID) > 1024 || len(raw) > 256<<10 {
		return true, nil
	}
	err := w.callbacks.handlers.Plan(ctx, providerprotocol.SessionPlanEvent{SessionID: p.SessionID, Change: c})
	if err != nil && w.callbacks.sessionFailed != nil {
		w.callbacks.sessionFailed(acp.SessionId(p.SessionID), err)
	}
	return true, err
}

func planID(stable, legacy string) string {
	if stable != "" {
		return stable
	}
	return legacy
}

func PublishPlan(p providerprotocol.SessionPlanEvent, publish func(providerprotocol.Event, func()) error) error {
	data, err := json.Marshal(p)
	if err != nil {
		return err
	}
	return publish(providerprotocol.Event{Type: providerprotocol.EventSessionPlan, Properties: data}, nil)
}
