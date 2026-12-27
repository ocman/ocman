package app

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/hostsvc"
	"github.com/ocman/ocman/internal/platformconnections"
	"github.com/ocman/ocman/internal/state/statetest"
	"github.com/ocman/ocman/internal/testutil"
)

type restartableCodex interface {
	hostsvc.RuntimeEnsurer
	SetMCPAddr(string)
	Close()
}

// Recovery starts while the connection is built, before the server has bound
// its MCP listener. The address is part of the supervisor's launch identity,
// so recovering without it replaced a healthy supervisor twice per restart.
func TestCodexSupervisorSurvivesSamePortRestart(t *testing.T) {
	const addr = "127.0.0.1:42"
	for _, named := range []bool{false, true} {
		t.Run(fmt.Sprintf("named=%t", named), func(t *testing.T) {
			dir := testutil.ShortTempDir(t, "cxr-") // short: the supervisor socket lives under the data dir
			bin, pids := filepath.Join(dir, "bin"), filepath.Join(dir, "pids")
			testutil.InstallProviderTmux(t, bin, pids)
			exe, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			testutil.WriteScript(t, filepath.Join(bin, "codex"), fmt.Sprintf("#!/bin/sh\n[ \"$1\" = --version ] && echo 'codex-cli 9.9.9' && exit 0\nOCMAN_TEST_FAKE_CODEX=1 exec %q\n", exe))
			testutil.WriteScript(t, filepath.Join(bin, "codex-acp"), fmt.Sprintf("#!/bin/sh\nOCMAN_TEST_FAKE_CODEX_ACP=1 exec %q\n", exe))
			t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
			t.Setenv("OCMAN_FAKE_PROVIDER_PID_DIR", pids)
			t.Setenv("OCMAN_TEST_FAKE_ACP_STATE", filepath.Join(dir, "acp-state.json"))
			t.Setenv("OCMAN_STATE_DB", filepath.Join(dir, "state.db"))
			t.Setenv("CODEX_HOME", t.TempDir())
			home, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}

			core := statetest.Open(t, platformconnections.Schema)
			store := platformconnections.New(core)
			input := platformconnections.Input{Kind: "codex", Name: "Codex", Configuration: "existing", Directory: home, Enabled: true}
			var seed platformconnections.Seed
			if !named {
				seed = platformconnections.Seed{ExistingInstallation: true, Connections: []platformconnections.Input{input}, DefaultKind: "codex"}
			}
			if _, err := store.Initialize(t.Context(), seed); err != nil {
				t.Fatal(err)
			}
			if named {
				_, err = store.Create(t.Context(), input)
			}
			if err != nil {
				t.Fatal(err)
			}
			start := func() restartableCodex {
				t.Helper()
				factory := connectionFactory{state: core, dataDir: dir}
				built, _, err := factory.buildCollection(t.Context(), store)
				if err != nil || len(built) != 1 {
					t.Fatalf("building the connection: %v %v", built, err)
				}
				p := built[0].(restartableCodex)
				t.Cleanup(p.Close)
				return p
			}

			first := start()
			first.SetMCPAddr(addr)
			before, err := first.EnsureRuntime(t.Context(), dir)
			if err != nil {
				t.Fatal(err)
			}
			first.Close()

			restarted := start()
			time.Sleep(300 * time.Millisecond) // the server binds its listener later
			restarted.SetMCPAddr(addr)
			after, err := restarted.EnsureRuntime(t.Context(), dir)
			if err != nil {
				t.Fatal(err)
			}
			launched, err := filepath.Glob(filepath.Join(dir, "p", "codex-*"))
			if err != nil {
				t.Fatal(err)
			}
			if after.Endpoint != before.Endpoint || len(launched) != 1 {
				t.Fatalf("restart replaced a healthy supervisor: %s -> %s, %d launched", before.Endpoint, after.Endpoint, len(launched))
			}
		})
	}
}
