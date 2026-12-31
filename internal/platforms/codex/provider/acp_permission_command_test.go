package codexprovider

import (
	"testing"

	"github.com/ocman/ocman/internal/platforms"
)

// codex-acp 2.16.1 and later send the command as Codex runs it, wrapped in a
// login shell. Permission rules name the command itself, so a wrapped one
// would pass by the user's deny rules.
func TestACPPermissionMatchesCommandWithoutShellWrapper(t *testing.T) {
	t.Setenv("FAKE_CODEX_APPROVAL", "1")
	h, _ := acpHarness(t)
	createACP(t, h)
	sendACP(t, h, platforms.SendMessageRequest{Message: "hello"})
	asked := h.next("permission.asked", nil)
	for _, key := range []string{"patterns", "always"} {
		if got := asked[key].([]any); len(got) != 1 || got[0] != "ls -a" {
			t.Errorf("%s = %v", key, got)
		}
	}
	if got := asked["metadata"].(map[string]any)["command"]; got != "ls -a" {
		t.Errorf("command = %v", got)
	}
}
