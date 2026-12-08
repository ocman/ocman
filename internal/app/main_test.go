package app

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/ocman/ocman/internal/platforms/antigravity"
	"github.com/ocman/ocman/internal/platforms/claude/provider/claudetest"
	claudecode "github.com/ocman/ocman/internal/platforms/claude/transport"
	"github.com/ocman/ocman/internal/platforms/codex/acptest"
	"github.com/ocman/ocman/internal/platforms/codex/appserver/codextest"
	codextransport "github.com/ocman/ocman/internal/platforms/codex/transport"
	"github.com/ocman/ocman/internal/testutil"
)

// TestMain keeps tests from running the real opencode binary. It also serves `ocman provider <id>` when a test's provider runtime
// launches the test binary as the supervisor executable.
func TestMain(m *testing.M) {
	if antigravity.RunProviderCommand(os.Args[1:]) || codextransport.RunProviderCommand(os.Args[1:]) || claudecode.RunProviderCommand(os.Args[1:]) {
		os.Exit(0)
	}
	// The fake `codex app-server` that codex-only tests put on PATH.
	if os.Getenv("OCMAN_TEST_FAKE_CODEX_ACP") != "" {
		acptest.Serve(os.Stdin, os.Stdout, acptest.Config{State: os.Getenv("OCMAN_TEST_FAKE_ACP_STATE"), Reply: codextest.LiveReply})
		os.Exit(0)
	}
	if os.Getenv("OCMAN_TEST_FAKE_CODEX") != "" {
		s := codextest.Serve(os.Stdin, os.Stdout, func(s *codextest.Server) {
			if path := os.Getenv("OCMAN_TEST_FAKE_ACP_STATE"); path != "" {
				acptest.ConfigureNative(s, path, true)
			}
		})
		<-s.Done()
		os.Exit(0)
	}
	skillCatalog = map[string][]byte{}
	for _, name := range []string{"ocman-factory", "ocman-routines", "ocman-sessions", "ocman-inbox", "ocman-artifacts"} {
		data, err := os.ReadFile(filepath.Join("..", "..", ".opencode", "skills", name, "SKILL.md"))
		if err != nil {
			panic(err)
		}
		skillCatalog[name] = data
	}
	installedOpenCodeMajor = func() (int, bool) { return 0, false }
	isolated := testutil.IsolateHost()
	code := claudetest.Run(m)
	isolated()
	os.Exit(code)
}
