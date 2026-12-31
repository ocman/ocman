package app

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/ocman/ocman/internal/platformconnections"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/platforms/copilot"
	"github.com/ocman/ocman/internal/state/statetest"
	"github.com/ocman/ocman/internal/testutil"
)

func TestCopilotConnectionUsesTheMachineConfiguration(t *testing.T) {
	home := t.TempDir()
	t.Setenv("COPILOT_HOME", home)
	configs := connectionConfigurations()
	if c := configs[copilot.ID]; c.Label != "GitHub Copilot" || c.ExistingDirectory != home || c.SeparateConfiguration {
		t.Fatalf("Copilot configuration = %+v", c)
	}
	core := statetest.Open(t, platformconnections.Schema)
	store, err := initializeConnections(t.Context(), core, false, nil, configs)
	if err != nil {
		t.Fatal(err)
	}
	c, err := store.Create(t.Context(), platformconnections.Input{Kind: copilot.ID, Name: "GitHub Copilot", Configuration: "existing", Directory: home, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	if p, err := (connectionFactory{state: core}).build(t.Context(), c); err == nil || p != nil {
		t.Fatalf("built without a data directory: %v, %v", p, err)
	}
	f := connectionFactory{state: core, dataDir: testutil.ShortTempDir(t, "cpc-")}
	p, err := f.build(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.(interface{ Close() }).Close)
	if p.ID() != copilot.ID || !p.Capabilities().Composer {
		t.Fatalf("built %s with %+v", p.ID(), p.Capabilities())
	}

	for name, want := range skillCatalog {
		if got, err := os.ReadFile(filepath.Join(home, "skills", name, "SKILL.md")); err != nil || !bytes.HasPrefix(got, want) {
			t.Errorf("skill %s is not in the Copilot home: %v", name, err)
		}
	}

	previous := inspectCopilotConfiguration
	t.Cleanup(func() { inspectCopilotConfiguration = previous })
	inspected := false
	inspectCopilotConfiguration = func(context.Context) (platforms.ConnectionInspection, error) {
		inspected = true
		return platforms.ConnectionInspection{}, nil
	}
	// Also a connection made from the platforms flag needs the version and tmux.
	bin := t.TempDir()
	testutil.WriteScript(t, filepath.Join(bin, "copilot"), "#!/bin/sh\necho 1.0.80\n")
	t.Setenv("PATH", bin+string(os.PathListSeparator)+"/bin")
	seeded := c
	seeded.LegacyKind = copilot.ID
	running := connectionLifecycle(f, platformconnections.NewRouter(store), []platforms.ID{platforms.ID(c.ID)}, []platforms.Integration{p})
	if check, err := running.Inspect(t.Context(), seeded); err != nil || check.Status != "dependencies-missing" || len(check.Checks) != 2 {
		t.Fatalf("seeded connection = %+v, %v", check, err)
	}
	if seeded.Kind = "codex"; keepsLegacyReadiness(seeded) {
		t.Fatal("a connection of another kind counts as seeded")
	}
	if seeded.LegacyKind = "codex"; !keepsLegacyReadiness(seeded) {
		t.Fatal("older platforms lost their readiness")
	}

	c.Enabled = false // an enabled connection that failed to build is not probed
	lifecycle := connectionLifecycle(f, platformconnections.NewRouter(store), nil, nil)
	if _, err := lifecycle.Inspect(t.Context(), c); err != nil || !inspected {
		t.Fatalf("connection check skipped the Copilot CLI: %v", err)
	}
}
