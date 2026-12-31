package app

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ocman/ocman/internal/hostsvc"
	"github.com/ocman/ocman/internal/platformconnections"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/platforms/kiro"
	"github.com/ocman/ocman/internal/state/statetest"
	"github.com/ocman/ocman/internal/testutil"
)

func TestKiroConnectionUsesTheMachineConfiguration(t *testing.T) {
	home := t.TempDir()
	t.Setenv("KIRO_HOME", home)
	configs := connectionConfigurations()
	if c := configs[kiro.ID]; c.Label != "Kiro" || c.ExistingDirectory != home || c.SeparateConfiguration {
		t.Fatalf("Kiro configuration = %+v", c)
	}
	core := statetest.Open(t, platformconnections.Schema)
	store, err := initializeConnections(t.Context(), core, false, nil, configs)
	if err != nil {
		t.Fatal(err)
	}
	c, err := store.Create(t.Context(), platformconnections.Input{Kind: kiro.ID, Name: "Kiro", Configuration: "existing", Directory: home, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	if p, err := (connectionFactory{state: core}).build(t.Context(), c); err == nil || p != nil {
		t.Fatalf("built without a data directory: %v, %v", p, err)
	}
	f := connectionFactory{state: core, dataDir: testutil.ShortTempDir(t, "krc-")}
	p, err := f.build(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.(interface{ Close() }).Close)
	if p.ID() != kiro.ID || !p.Capabilities().Composer {
		t.Fatalf("built %s with %+v", p.ID(), p.Capabilities())
	}

	for name, want := range skillCatalog {
		if got, err := os.ReadFile(filepath.Join(home, "skills", name, "SKILL.md")); err != nil || !bytes.HasPrefix(got, want) {
			t.Errorf("skill %s is not in the Kiro home: %v", name, err)
		}
	}

	previous := inspectKiroConfiguration
	t.Cleanup(func() { inspectKiroConfiguration = previous })
	inspected := false
	inspectKiroConfiguration = func(context.Context) (platforms.ConnectionInspection, error) {
		inspected = true
		return platforms.ConnectionInspection{}, nil
	}
	c.Enabled = false // an enabled connection that failed to build is not probed
	lifecycle := connectionLifecycle(f, platformconnections.NewRouter(store), nil, nil)
	if _, err := lifecycle.Inspect(t.Context(), c); err != nil || !inspected {
		t.Fatalf("connection check skipped the Kiro CLI: %v", err)
	}
}

// The CLI-only availability that history needs must not pass for readiness.
func TestSeededKiroConnectionNeedsItsPrerequisites(t *testing.T) {
	home, bin := t.TempDir(), t.TempDir()
	t.Setenv("KIRO_HOME", home)
	t.Setenv("PATH", bin)
	testutil.WriteScript(t, filepath.Join(bin, "kiro-cli"), "#!/bin/sh\necho 'kiro-cli 3.14.0'\n")
	core := statetest.Open(t, platformconnections.Schema)
	store, err := initializeConnections(t.Context(), core, true, map[string]bool{kiro.ID: true}, connectionConfigurations())
	if err != nil {
		t.Fatal(err)
	}
	c, err := store.Legacy(t.Context(), kiro.ID)
	if err != nil {
		t.Fatal(err)
	}
	f := connectionFactory{state: core, dataDir: testutil.ShortTempDir(t, "krs-")}
	p, err := f.build(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.(interface{ Close() }).Close)
	lifecycle := connectionLifecycle(f, platformconnections.NewRouter(store), []platforms.ID{platforms.ID(c.ID)}, []platforms.Integration{p})
	inspect := func() hostsvc.ConnectionCheck {
		t.Helper()
		check, err := lifecycle.Inspect(t.Context(), c)
		if err != nil {
			t.Fatal(err)
		}
		return check
	}
	if check := inspect(); check.Status != "dependencies-missing" || len(check.Checks) != 2 {
		t.Fatalf("without tmux = %+v", check)
	}
	testutil.WriteScript(t, filepath.Join(bin, "tmux"), "#!/bin/sh\nexit 0\n")
	if check := inspect(); check.Status != "ready" {
		t.Fatalf("with tmux = %+v", check)
	}
}

// The CLI can use another home through its environment, or because the directory
// behind the same path changed.
func TestKiroConnectionRefusesAHomeTheCLINoLongerUses(t *testing.T) {
	dir := t.TempDir()
	first, second, link := filepath.Join(dir, "first"), filepath.Join(dir, "second"), filepath.Join(dir, "kiro")
	for _, home := range []string{first, second} {
		if err := os.Mkdir(home, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(first, link); err != nil {
		t.Fatal(err)
	}
	t.Setenv("KIRO_HOME", link)
	core := statetest.Open(t, platformconnections.Schema)
	store, err := initializeConnections(t.Context(), core, false, nil, connectionConfigurations())
	if err != nil {
		t.Fatal(err)
	}
	input := platformconnections.Input{Kind: kiro.ID, Name: "Kiro", Configuration: "existing", Directory: link, Enabled: true}
	c, err := store.Create(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	f := connectionFactory{state: core, dataDir: testutil.ShortTempDir(t, "krt-")}
	for _, same := range []string{link, first} {
		t.Setenv("KIRO_HOME", same)
		p, err := f.build(t.Context(), c)
		if err != nil {
			t.Fatalf("the same home as %s: %v", same, err)
		}
		p.(interface{ Close() }).Close()
	}
	t.Setenv("KIRO_HOME", second)
	if p, err := f.build(t.Context(), c); err == nil || p != nil || !strings.Contains(err.Error(), second) {
		t.Fatalf("built with another home: %v, %v", p, err)
	}

	t.Setenv("KIRO_HOME", link)
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(second, link); err != nil {
		t.Fatal(err)
	}
	if p, err := f.build(t.Context(), c); err == nil || p != nil {
		t.Fatalf("built with the home behind a changed link: %v", p)
	}
	// The CLI still uses the saved home, so only the link must be ignored.
	t.Setenv("KIRO_HOME", first)
	p, err := f.build(t.Context(), c)
	if err != nil {
		t.Fatalf("the saved home without its link: %v", err)
	}
	p.(interface{ Close() }).Close()
	if entries, err := os.ReadDir(second); err != nil || len(entries) != 0 {
		t.Fatalf("wrote to the other home: %v, %v", entries, err)
	}
}
