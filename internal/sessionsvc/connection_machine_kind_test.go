package sessionsvc

import (
	"testing"

	"github.com/ocman/ocman/internal/platformconnections"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/platforms/owned"
	"github.com/ocman/ocman/internal/sessioncatalog"
	"github.com/ocman/ocman/internal/state/statetest"
	"github.com/ocman/ocman/internal/statev2/statev2test"
)

// These kinds have one connection per machine, which a seed can create.
func TestMachineKindScopeCreatesOnTheSeededConnection(t *testing.T) {
	for _, kind := range []string{"kiro", "copilot"} {
		t.Run(kind, func(t *testing.T) { createOnSeededConnection(t, kind) })
	}
}

func createOnSeededConnection(t *testing.T, kind string) {
	t.Helper()
	db, home := statetest.Open(t, sessioncatalog.Schema, platformconnections.Schema), t.TempDir()
	catalogue, err := sessioncatalog.New(db)
	if err != nil {
		t.Fatal(err)
	}
	store := platformconnections.New(db).WithKiroDirectory(home).WithCopilotDirectory(home)
	if _, err := store.Initialize(t.Context(), platformconnections.Seed{ExistingInstallation: true, DefaultKind: kind,
		Connections: []platformconnections.Input{{Kind: kind, Name: kind, Configuration: "existing", Directory: home, Enabled: true}}}); err != nil {
		t.Fatal(err)
	}
	c, err := store.Legacy(t.Context(), kind)
	if err != nil {
		t.Fatal(err)
	}
	native := &identityPlatform{fakePlatform: &fakePlatform{id: platforms.ID(kind), available: true}, sourceKey: home}
	adapter, err := owned.New(t.Context(), &inspectedIdentityPlatform{native}, catalogue, statev2test.Open(t), "owner")
	if err != nil {
		t.Fatal(err)
	}
	registry, router := platforms.NewRegistry(), platformconnections.NewRouter(store)
	registry.Register(adapter)
	if err := router.Bind(t.Context(), c.ID, adapter); err != nil {
		t.Fatal(err)
	}
	if err := registry.EnableCanonicalSessions(); err != nil {
		t.Fatal(err)
	}
	svc := New(registry, Hooks{})
	if err := svc.WithConnections(router, catalogue, "owner"); err != nil {
		t.Fatal(err)
	}
	response, err := svc.Create(t.Context(), kind, identityRequest())
	if err != nil || len(native.creates) != 1 {
		t.Fatalf("create = %+v, %v after %d native calls", response, err, len(native.creates))
	}
	if id, err := store.SessionConnection(t.Context(), response.ID); err != nil || id != c.ID {
		t.Fatalf("session belongs to %q, %v; want %q", id, err, c.ID)
	}
}
