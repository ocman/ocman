package codexprovider

import (
	"strings"
	"testing"

	"github.com/ocman/ocman/internal/platforms/codex/acptest"
)

func TestACPDefaultsToCodexReview(t *testing.T) {
	for _, tc := range []struct{ name, set, want string }{
		{"unset", "", "agent"},
		{"Ocman review", "workspace-write", "workspace-write"},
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
		{"absent", []string{"A=1"}, "agent"},
		{"empty", []string{"INITIAL_AGENT_MODE="}, "agent"},
		{"set", []string{"INITIAL_AGENT_MODE=agent-full-access"}, "agent-full-access"},
		{"last entry wins", []string{"INITIAL_AGENT_MODE=read-only", "INITIAL_AGENT_MODE="}, "agent"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := ""
			for _, entry := range withAgentMode(tc.env) {
				if value, ok := strings.CutPrefix(entry, "INITIAL_AGENT_MODE="); ok {
					got = value
				}
			}
			if got != tc.want {
				t.Fatalf("mode = %q, want %q", got, tc.want)
			}
		})
	}
}
