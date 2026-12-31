package app

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/ocman/ocman/internal/platformconnections"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/platforms/junie"
	"github.com/ocman/ocman/internal/state/statetest"
	"github.com/ocman/ocman/internal/testutil"
)

func TestJunieConnectionUsesTheMachineConfiguration(t *testing.T) {
	home := t.TempDir()
	t.Setenv("JUNIE_HOME", home)
	configs := connectionConfigurations()
	if c := configs[junie.ID]; c.Label != "Junie" || c.ExistingDirectory != home || c.SeparateConfiguration {
		t.Fatalf("Junie configuration = %+v", c)
	}
	core := statetest.Open(t, platformconnections.Schema)
	store, err := initializeConnections(t.Context(), core, false, nil, configs)
	if err != nil {
		t.Fatal(err)
	}
	c, err := store.Create(t.Context(), platformconnections.Input{Kind: junie.ID, Name: "Junie", Configuration: "existing", Directory: home, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	if p, err := (connectionFactory{state: core}).build(t.Context(), c); err == nil || p != nil {
		t.Fatalf("built without a data directory: %v, %v", p, err)
	}
	f := connectionFactory{state: core, dataDir: testutil.ShortTempDir(t, "jnc-")}
	p, err := f.build(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.(interface{ Close() }).Close)
	if p.ID() != junie.ID || !p.Capabilities().Composer {
		t.Fatalf("built %s with %+v", p.ID(), p.Capabilities())
	}

	for name, want := range skillCatalog {
		if got, err := os.ReadFile(filepath.Join(home, "skills", name, "SKILL.md")); err != nil || !bytes.HasPrefix(got, want) {
			t.Errorf("skill %s is not in the Junie home: %v", name, err)
		}
	}

	previous := inspectJunieConfiguration
	t.Cleanup(func() { inspectJunieConfiguration = previous })
	inspected := false
	inspectJunieConfiguration = func(context.Context) (platforms.ConnectionInspection, error) {
		inspected = true
		return platforms.ConnectionInspection{}, nil
	}
	c.Enabled = false // an enabled connection that failed to build is not probed
	lifecycle := connectionLifecycle(f, platformconnections.NewRouter(store), nil, nil)
	if _, err := lifecycle.Inspect(t.Context(), c); err != nil || !inspected {
		t.Fatalf("connection check skipped the Junie CLI: %v", err)
	}
}
