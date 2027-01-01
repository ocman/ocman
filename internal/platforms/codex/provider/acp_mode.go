package codexprovider

import "strings"

const agentModeEnv = "INITIAL_AGENT_MODE"

// defaultAgentMode lets Codex's reviewer handle approvals in the workspace
// sandbox. Ocman handles permission requests the adapter forwards.
const defaultAgentMode = "agent"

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
