package acpexec

import (
	"context"
	"encoding/json"
	"testing"

	acp "github.com/coder/acp-go-sdk"
	"github.com/ocman/ocman/internal/providerprotocol"
)

func TestPlanDialectsAndRemoval(t *testing.T) {
	var got []providerprotocol.SessionPlanEvent
	w := &wire{callbacks: callbacks{handlers: Handlers{Plan: func(_ context.Context, e providerprotocol.SessionPlanEvent) error {
		got = append(got, e)
		return nil
	}}}}
	for _, raw := range []string{
		`{"sessionId":"thread","update":{"sessionUpdate":"plan","entries":[{"content":"Step","priority":"high","status":"in_progress"}]}}`,
		`{"sessionId":"thread","update":{"sessionUpdate":"plan_update","plan":{"planId":"legacy","type":"markdown","content":"## Steps"}}}`,
		`{"sessionId":"thread","update":{"sessionUpdate":"plan_removed","id":"legacy"}}`,
	} {
		if _, err := w.handle(t.Context(), acp.ClientMethodSessionUpdate, json.RawMessage(raw)); err != nil {
			t.Fatal(err)
		}
	}
	if len(got) != 3 || got[0].SessionID != "thread" || got[0].Plan.ID == got[1].Plan.ID ||
		len(got[0].Plan.Entries) != 1 || got[0].Plan.Entries[0].Status != "in_progress" || got[1].Plan.Markdown != "## Steps" ||
		!got[2].Removed || got[2].Plan.ID != got[1].Plan.ID {
		t.Fatalf("plan changes: %+v", got)
	}
}
