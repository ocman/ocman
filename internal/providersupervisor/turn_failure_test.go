package providersupervisor

import (
	"strings"
	"testing"

	"github.com/ocman/ocman/internal/sessionfailure"
)

// A replay carries the failure identity stamped when the event was published.
func TestTurnFailureIdentitySurvivesReplay(t *testing.T) {
	s := supervisor(t)
	publish(t, s, "session.error", `{"sessionID":"s","error":{"message":"failed"}}`)
	failure, ok := sessionfailure.Parse(s.sessions["s"].records[0].Event.Properties)
	if !ok || failure.EventID == "" || failure.OccurredAt <= 0 {
		t.Fatalf("failure = %+v", failure)
	}
	for range 2 {
		if body := replayed(t, s); !strings.Contains(body, failure.EventID) {
			t.Fatalf("replay lost identity %s: %s", failure.EventID, body)
		}
	}
}
