package providersupervisor

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/ocman/ocman/internal/providerprotocol"
	"github.com/ocman/ocman/internal/sessionfailure"
)

func TestTurnFailureIdentityIsWrittenToSpool(t *testing.T) {
	s, err := New(t.TempDir(), Backend{})
	if err != nil {
		t.Fatal(err)
	}
	input := providerprotocol.Event{Type: "session.error", Properties: json.RawMessage(`{"sessionID":"s","error":{"message":"failed"}}`)}
	if err := s.Publish(input, nil); err != nil {
		t.Fatal(err)
	}
	stored, err := os.ReadFile(s.path("s"))
	if err != nil {
		t.Fatal(err)
	}
	var rec record
	if err := json.Unmarshal(stored, &rec); err != nil {
		t.Fatal(err)
	}
	live, liveOK := sessionfailure.Parse(s.sessions["s"].records[0].Event.Properties)
	durable, durableOK := sessionfailure.Parse(rec.Event.Properties)
	if !liveOK || !durableOK || durable != live || durable.EventID == "" || durable.OccurredAt <= 0 {
		t.Fatalf("live=%+v durable=%+v", live, durable)
	}
}
