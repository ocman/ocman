package app

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/ocruntime"
	"github.com/ocman/ocman/internal/platformconnections"
	"github.com/ocman/ocman/internal/state"
	"github.com/ocman/ocman/internal/state/statetest"
	"github.com/ocman/ocman/internal/testutil"
)

func plantLeftovers(t *testing.T, dataDir string, names ...string) {
	t.Helper()
	old := time.Now().Add(-48 * time.Hour)
	for _, name := range names {
		dir := filepath.Join(dataDir, "p", name)
		if err := os.MkdirAll(filepath.Join(dir, "spool"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(dir, old, old); err != nil {
			t.Fatal(err)
		}
	}
	config := filepath.Join(dataDir, "claude-mcp-0123456789ab.json")
	if err := os.WriteFile(config, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(config, old, old); err != nil {
		t.Fatal(err)
	}
}

func exists(path string) bool { _, err := os.Lstat(path); return err == nil }

// Named accounts and the machine-wide integrations share one runtime
// directory, so a row in either inventory protects its supervisor.
func TestRuntimeSweepKeepsEveryManagedSupervisor(t *testing.T) {
	const legacy, named, leftover = "codex-0123456789ab-abcdef-000000000001", "codex-0123456789ab-abcdef-000000000002", "codex-0123456789ab-abcdef-000000000003"
	bin := t.TempDir()
	testutil.WriteScript(t, filepath.Join(bin, "tmux"), "#!/bin/sh\nexit 1\n") // no session exists
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	dataDir := testutil.ShortTempDir(t, "rk-") // short: unix socket path limit
	plantLeftovers(t, dataDir, legacy, named, leftover)
	core := statetest.Open(t, platformconnections.Schema)
	store := platformconnections.New(core)
	if _, err := store.Initialize(t.Context(), platformconnections.Seed{}); err != nil {
		t.Fatal(err)
	}
	c, err := store.Create(t.Context(), platformconnections.Input{Kind: "codex", Name: "Account", Configuration: "existing", Directory: t.TempDir(), Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	account, err := platformconnections.NewRuntimeStore(t.Context(), core, c)
	if err != nil {
		t.Fatal(err)
	}
	for id, rows := range map[string]interface {
		UpsertManagedProvider(ctx context.Context, platform, root string, inst state.ManagedInstance) error
	}{legacy: core, named: account} {
		if err := rows.UpsertManagedProvider(t.Context(), "codex", "/root", state.ManagedInstance{RuntimeID: id, Kind: ocruntime.KindProviderTmux}); err != nil {
			t.Fatal(err)
		}
	}
	sweepRuntimeLeftovers(t.Context(), store, dataDir)
	runtimes := filepath.Join(dataDir, "p")
	if !exists(filepath.Join(runtimes, legacy)) || !exists(filepath.Join(runtimes, named)) {
		t.Fatal("swept a supervisor with a managed row")
	}
	if exists(filepath.Join(runtimes, leftover)) || exists(filepath.Join(dataDir, "claude-mcp-0123456789ab.json")) {
		t.Fatal("leftovers of stopped supervisors survived")
	}

	// Without an inventory nothing is known to be unmanaged.
	plantLeftovers(t, dataDir, leftover)
	if err := core.Close(); err != nil {
		t.Fatal(err)
	}
	sweepRuntimeLeftovers(t.Context(), store, dataDir)
	if !exists(filepath.Join(runtimes, leftover)) || !exists(filepath.Join(dataDir, "claude-mcp-0123456789ab.json")) {
		t.Fatal("swept without a readable inventory")
	}
}

func TestStartupSweepsRuntimeLeftovers(t *testing.T) {
	if runOcmanChild() {
		return
	}
	dir := testutil.ShortTempDir(t, "rs-")
	testutil.InstallProviderTmux(t, filepath.Join(dir, "bin"), filepath.Join(dir, "pids"))
	const leftover = "codex-0123456789ab-abcdef-000000000001"
	plantLeftovers(t, dir, leftover)
	_, out, stop := startClaudeOcman(t, t.Name(), dir, "OCMAN_STATE_DB="+filepath.Join(dir, "state.db"), "OCMAN_FAKE_PROVIDER_PID_DIR="+filepath.Join(dir, "pids"))
	defer func() {
		stop()
		if t.Failed() {
			t.Log(out.String())
		}
	}()
	eventually(t, "startup sweep", func() bool {
		return !exists(filepath.Join(dir, "p", leftover)) && !exists(filepath.Join(dir, "claude-mcp-0123456789ab.json"))
	})
}
