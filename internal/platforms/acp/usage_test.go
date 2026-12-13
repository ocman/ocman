package acpexec

import (
	"encoding/json"
	"errors"
	"testing"

	acp "github.com/coder/acp-go-sdk"
	"github.com/ocman/ocman/internal/providerprotocol"
)

func TestPublishUsage(t *testing.T) {
	writeErr := errors.New("spool unavailable")
	calls := 0
	publish := func(e providerprotocol.Event, _ func()) error {
		calls++
		var got providerprotocol.ReportedUsageEvent
		if err := json.Unmarshal(e.Properties, &got); err != nil {
			t.Fatal(err)
		}
		if e.Type != providerprotocol.EventReportedUsage || got.SessionID != "thread" || got.Used != 0 || got.Size != 100 || !got.Valid() || got.Cost == nil || got.Cost.Currency != "credits" {
			t.Fatalf("usage event = %+v (%s)", got, e.Type)
		}
		return writeErr
	}
	if err := PublishUsage("thread", &acp.SessionUsageUpdate{Used: -1}, publish); err != nil || calls != 0 {
		t.Fatalf("invalid usage published: %d calls, %v", calls, err)
	}
	if err := PublishUsage("thread", &acp.SessionUsageUpdate{Size: 100, Cost: &acp.Cost{Currency: "credits"}}, publish); !errors.Is(err, writeErr) || calls != 1 {
		t.Fatalf("valid usage: %d calls, %v", calls, err)
	}
}
