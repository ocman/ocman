package app

import (
	"context"
	"testing"

	"github.com/ocman/ocman/internal/platformconnections"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/platforms/grok"
	"github.com/ocman/ocman/internal/state/statetest"
)

func TestGrokConnectionUsesTheMachineConfiguration(t *testing.T) {
	home := t.TempDir()
	t.Setenv("GROK_HOME", home)
	configs := connectionConfigurations()
	if c := configs[grok.ID]; c.Label != "Grok" || c.ExistingDirectory != home || c.SeparateConfiguration {
		t.Fatalf("Grok configuration = %+v", c)
	}
	core := statetest.Open(t, platformconnections.Schema)
	store, err := initializeConnections(t.Context(), core, false, nil, configs)
	if err != nil {
		t.Fatal(err)
	}
	c, err := store.Create(t.Context(), platformconnections.Input{Kind: grok.ID, Name: "Grok", Configuration: "existing", Directory: home, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	p, err := (connectionFactory{state: core}).build(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.(interface{ Close() }).Close)
	if p.ID() != grok.ID {
		t.Fatalf("built %s", p.ID())
	}

	previous := inspectGrokConfiguration
	t.Cleanup(func() { inspectGrokConfiguration = previous })
	inspected := false
	inspectGrokConfiguration = func(context.Context) (platforms.ConnectionInspection, error) {
		inspected = true
		return platforms.ConnectionInspection{}, nil
	}
	c.Enabled = false // an enabled connection that failed to build is not probed
	lifecycle := connectionLifecycle(connectionFactory{state: core}, platformconnections.NewRouter(store), nil, nil)
	if _, err := lifecycle.Inspect(t.Context(), c); err != nil || !inspected {
		t.Fatalf("connection check skipped the Grok CLI: %v", err)
	}
}
