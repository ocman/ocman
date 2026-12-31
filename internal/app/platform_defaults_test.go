package app

import (
	"flag"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/ocman/ocman/internal/testutil"
)

func TestPlatformsFlagIsDeprecated(t *testing.T) {
	if os.Getenv("OCMAN_TEST_PLATFORM_HELP") == "1" {
		os.Args = []string{"ocman", "-h"}
		flag.CommandLine = flag.NewFlagSet("ocman", flag.ExitOnError)
		run()
		return
	}
	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestPlatformsFlagIsDeprecated$")
	cmd.Env = testutil.IsolatedEnv("OCMAN_TEST_PLATFORM_HELP=1", "WAILS_BINDINGS=", "HOME="+t.TempDir())
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("help: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), "deprecated: comma-separated platforms (opencode, claudecode, codex, antigravity, grok, junie, kiro, copilot)") {
		t.Fatalf("-platforms help must list the known platforms as deprecated:\n%s", out)
	}
}
