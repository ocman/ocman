package providersupervisor

import (
	"strings"
	"testing"
)

// A drain that replaces an outdated build must not lose work the process holds.
func TestPreservingDrainKeepsHeldAndUnrecordedWork(t *testing.T) {
	const preserve = "/drain-idle?preserve=1&token=build"
	for _, work := range []string{"held", "unacknowledged turn"} {
		t.Run(work, func(t *testing.T) {
			s := supervisor(t)
			if work == "held" {
				s.backend.Held = func() bool { return true }
			} else {
				publish(t, s, "session.status", `{"sessionID":"s","status":{"type":"busy"}}`)
				publish(t, s, "session.idle", `{"sessionID":"s"}`)
			}
			if w := request(s, "POST", preserve, ""); !strings.Contains(w.Body.String(), `"idle":false`) {
				t.Fatal(w.Body.String())
			}
			if err := s.BeginTurn("next", nil); err != nil {
				t.Fatalf("kept supervisor refuses work: %v", err)
			}
		})
	}
	s := supervisor(t)
	s.backend.Held = func() bool { return false }
	if w := request(s, "POST", preserve, ""); !strings.Contains(w.Body.String(), `"idle":true`) {
		t.Fatal(w.Body.String())
	}
}

// Asking about held work pauses nothing, and a turn that ran meanwhile makes
// the answer stale.
func TestPreservingDrainNeverRefusesARacingTurn(t *testing.T) {
	s := supervisor(t)
	s.backend.Held = func() bool {
		if w := request(s, "POST", "/sessions/s/send", ""); w.Code == 409 {
			t.Error("a send was refused while the drain was being decided")
		}
		publish(t, s, "session.status", `{"sessionID":"s","status":{"type":"idle"}}`)
		return false
	}
	if w := request(s, "POST", "/drain-idle?preserve=1&token=build", ""); !strings.Contains(w.Body.String(), `"idle":false`) {
		t.Fatal(w.Body.String())
	}
}
