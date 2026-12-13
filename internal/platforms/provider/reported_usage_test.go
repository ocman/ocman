package provider

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/providerprotocol"
	"github.com/ocman/ocman/internal/sessionusage"
)

func TestObserveReportedUsageRetriesBeforeAdvancingCursor(t *testing.T) {
	writeErr := errors.New("usage storage unavailable")
	calls := 0
	a := &Adapter{seq: 1, sink: platforms.SessionEventSink{OnReportedUsage: func(_ context.Context, id string, usage sessionusage.ReportedUsage) error {
		calls++
		if id != "thread" || usage.Cost == nil || usage.Cost.Currency != "credits" {
			t.Fatalf("reported usage = %q %+v", id, usage)
		}
		if calls == 1 {
			return writeErr
		}
		return nil
	}}}
	e := providerprotocol.Event{Type: providerprotocol.EventReportedUsage, Properties: json.RawMessage(`{"sessionID":"thread","used":0,"size":100,"observedAt":1,"cost":{"amount":0,"currency":"credits"}}`)}
	if _, err := a.observe(2, e); !errors.Is(err, writeErr) || a.seq != 1 {
		t.Fatalf("failed record advanced cursor: %d, %v", a.seq, err)
	}
	if _, err := a.observe(2, e); err != nil || a.seq != 2 {
		t.Fatalf("retry: cursor %d, error %v", a.seq, err)
	}
	if _, err := a.observe(2, e); err != nil || calls != 2 {
		t.Fatalf("duplicate replay: calls %d, error %v", calls, err)
	}
}
