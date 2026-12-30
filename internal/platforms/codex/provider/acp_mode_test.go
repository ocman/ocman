package codexprovider

import (
	"testing"

	"github.com/ocman/ocman/internal/platforms/codex/acptest"
)

// The adapter's own default mode lets Codex's reviewer answer approvals, so
// ocman's rules, judge and user would never see them.
func TestACPStartsInAModeThatAsksOcman(t *testing.T) {
	for _, tc := range []struct{ name, set, want string }{
		{"unset", "", "workspace-write"},
		{"user's choice", "read-only", "read-only"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("INITIAL_AGENT_MODE", tc.set)
			h, path := acpHarness(t)
			createACP(t, h)
			if got := acptest.ReadState(path).AgentMode; got != tc.want {
				t.Fatalf("agent mode = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestWithAgentMode(t *testing.T) {
	for _, tc := range []struct {
		name string
		env  []string
		want string
	}{
		{"absent", []string{"A=1"}, "workspace-write"},
		{"empty", []string{"INITIAL_AGENT_MODE="}, "workspace-write"},
		{"set", []string{"INITIAL_AGENT_MODE=agent-full-access"}, "agent-full-access"},
		{"last entry wins", []string{"INITIAL_AGENT_MODE=agent", "INITIAL_AGENT_MODE="}, "workspace-write"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := ""
			for _, entry := range withAgentMode(tc.env) {
				if len(entry) > 19 && entry[:19] == "INITIAL_AGENT_MODE=" {
					got = entry[19:]
				}
			}
			if got != tc.want {
				t.Fatalf("mode = %q, want %q", got, tc.want)
			}
		})
	}
}
