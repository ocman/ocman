package app

import (
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/ocman/ocman/internal/testutil"
)

// Claude's command accepts any provider name, so every other platform must be
// asked first. Each reports its own missing flags, before it starts a CLI.
func TestProviderCommandReachesItsPlatform(t *testing.T) {
	if id := os.Getenv("OCMAN_TEST_PROVIDER"); id != "" {
		os.Args = []string{"ocman", "provider", id}
		Run("dev", skillCatalog)
		return
	}
	for _, id := range []string{"antigravity", "grok", "junie", "kiro", "copilot"} {
		cmd := exec.Command(os.Args[0], "-test.run=^TestProviderCommandReachesItsPlatform$")
		cmd.Env = testutil.IsolatedEnv("OCMAN_TEST_PROVIDER=" + id)
		out, err := cmd.CombinedOutput()
		if want := "provider " + id + " requires absolute"; err == nil || !strings.Contains(string(out), want) {
			t.Errorf("ocman provider %s: %v, output %q, want %q", id, err, out, want)
		}
	}
}
