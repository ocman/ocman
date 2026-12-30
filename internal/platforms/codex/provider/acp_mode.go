package codexprovider

import "strings"

const agentModeEnv = "INITIAL_AGENT_MODE"

// defaultAgentMode lets Codex edit the workspace and sends every other request
// to ocman. codex-acp's own default, "agent", has Codex's automatic reviewer
// answer them first, so ocman's rules, judge and user would not see them.
const defaultAgentMode = "workspace-write"

// withAgentMode sets the mode codex-acp opens sessions in, unless the user's
// environment already names one.
func withAgentMode(env []string) []string {
	mode := ""
	for _, entry := range env {
		if value, ok := strings.CutPrefix(entry, agentModeEnv+"="); ok {
			mode = value // the last entry wins, as it does for the child
		}
	}
	if mode != "" {
		return env
	}
	return append(env, agentModeEnv+"="+defaultAgentMode)
}
