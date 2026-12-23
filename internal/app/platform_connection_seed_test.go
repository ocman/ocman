package app

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/ocman/ocman/internal/platformconnections"
	"github.com/ocman/ocman/internal/server"
	"github.com/ocman/ocman/internal/state"
	"github.com/ocman/ocman/internal/state/statetest"
)

func TestConnectionSeedUsesPreOpenSnapshotAndNeverReseeds(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.db")
	existed, err := existingInstallation(path)
	if err != nil || existed {
		t.Fatalf("fresh snapshot: %v %v", existed, err)
	}
	db, err := state.Open(path, server.ModuleSchemas()...)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	store, err := initializeConnections(t.Context(), db, existed, map[string]bool{"claudecode": true}, connectionConfigurations())
	if err != nil {
		t.Fatal(err)
	}
	collection, err := store.Read(t.Context())
	if err != nil || !collection.Initialized || collection.OnboardingComplete || len(collection.Connections) != 0 {
		t.Fatalf("fresh: %+v %v", collection, err)
	}
	if _, err := initializeConnections(t.Context(), db, true, map[string]bool{"claudecode": true}, connectionConfigurations()); err != nil {
		t.Fatal(err)
	}
	collection, err = store.Read(t.Context())
	if err != nil || len(collection.Connections) != 0 || collection.OnboardingComplete {
		t.Fatalf("reseeded: %+v %v", collection, err)
	}
}

func TestMigratedSeedKeepsDisabledReferencesAndEffectiveOriginalDefault(t *testing.T) {
	db, err := state.Open(filepath.Join(t.TempDir(), "state.db"), server.ModuleSchemas()...)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.PinSession(t.Context(), "opencode", "old-native"); err != nil {
		t.Fatal(err)
	}
	store, err := initializeConnections(t.Context(), db, true, map[string]bool{"claudecode": true}, connectionConfigurations())
	if err != nil {
		t.Fatal(err)
	}
	claude, err := store.Legacy(t.Context(), "claudecode")
	if err != nil {
		t.Fatal(err)
	}
	openCode, err := store.Legacy(t.Context(), "opencode")
	if err != nil || openCode.Enabled {
		t.Fatalf("disabled original reference lost: %+v %v", openCode, err)
	}
	def, err := store.Default(t.Context())
	if err != nil || def.ID != claude.ID {
		t.Fatalf("migration changed effective default: %+v %v", def, err)
	}
	if err := store.Remove(t.Context(), claude.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := initializeConnections(t.Context(), db, true, map[string]bool{"opencode": true}, connectionConfigurations()); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Default(t.Context()); !errors.Is(err, platformconnections.ErrUnavailable) {
		t.Fatal("removed default switched account", err)
	}
}

func TestConnectionAuthSurvivesCompositionRestart(t *testing.T) {
	dir := t.TempDir()
	db, err := state.Open(filepath.Join(dir, "state.db"), platformconnections.Schema)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	f := connectionFactory{state: db, dataDir: dir}
	c := platformconnections.Connection{ID: "cnx_account", Kind: "opencode"}
	a, err := f.connectionAuth(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	b, err := f.connectionAuth(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	if !a.Enabled() || a != b {
		t.Fatal("connection auth rotated across restart")
	}
	c.ID = "cnx_other"
	other, err := f.connectionAuth(t.Context(), c)
	if err != nil || a == other {
		t.Fatal("connections shared auth", err)
	}
}

func TestExistingInstallationRejectsMissingOrEmptyState(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.db")
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if existed, err := existingInstallation(path); err != nil || existed {
		t.Fatalf("empty state: %v %v", existed, err)
	}
	if err := os.WriteFile(path, []byte("preexisting"), 0600); err != nil {
		t.Fatal(err)
	}
	if existed, err := existingInstallation(path); err != nil || !existed {
		t.Fatalf("preexisting state: %v %v", existed, err)
	}
}

func TestPlatformsFlagOnlySeedsTheFirstStart(t *testing.T) {
	enabledKinds := func(t *testing.T, store *platformconnections.Store) []string {
		t.Helper()
		collection, err := store.Read(t.Context())
		if err != nil || !collection.Initialized {
			t.Fatalf("collection: %+v %v", collection, err)
		}
		var kinds []string
		for _, c := range collection.Connections {
			if c.Enabled {
				kinds = append(kinds, c.Kind)
			}
		}
		return kinds
	}
	for _, existed := range []bool{false, true} {
		core := statetest.Open(t, server.ModuleSchemas()...)
		if _, _, err := startupConnections(t.Context(), core, existed, "unknown", connectionConfigurations()); err == nil {
			t.Fatal("unknown platform accepted")
		}
		store, enabled, err := startupConnections(t.Context(), core, existed, " codex, claudecode ", connectionConfigurations())
		if err != nil {
			t.Fatal(err)
		}
		want := []string{"claudecode", "codex"}
		if got := enabledKinds(t, store); !slices.Equal(got, want) || !slices.Equal(enabled, want) {
			t.Fatalf("existed=%v seeded %v, active %v", existed, got, enabled)
		}
		if c, err := store.Read(t.Context()); err != nil || !c.OnboardingComplete {
			t.Fatalf("seeded start still asks for onboarding: %+v %v", c, err)
		}
		// Later starts ignore the flag and the retired setting, even values
		// that are no longer valid.
		if err := core.SetSetting(t.Context(), "platforms.enabled", "retired"); err != nil {
			t.Fatal(err)
		}
		for _, selection := range []string{"opencode", "unknown", ""} {
			store, enabled, err = startupConnections(t.Context(), core, true, selection, connectionConfigurations())
			if err != nil || !slices.Equal(enabled, want) {
				t.Fatalf("%q: %v, %v", selection, enabled, err)
			}
			if got := enabledKinds(t, store); !slices.Equal(got, want) {
				t.Fatalf("%q changed saved connections to %v", selection, got)
			}
		}
	}
}

// An upgrade keeps the platforms selected in Settings, not a launch option.
func TestUpgradeKeepsStoredPlatformsOverFlag(t *testing.T) {
	core := statetest.Open(t, server.ModuleSchemas()...)
	if err := core.SetSetting(t.Context(), "platforms.enabled", "claudecode"); err != nil {
		t.Fatal(err)
	}
	for _, selection := range []string{"codex", ""} {
		store, enabled, err := startupConnections(t.Context(), core, true, selection, connectionConfigurations())
		if err != nil || !slices.Equal(enabled, []string{"claudecode"}) {
			t.Fatalf("%q enabled %v, %v", selection, enabled, err)
		}
		if c, err := store.Legacy(t.Context(), "claudecode"); err != nil || !c.Enabled {
			t.Fatalf("stored selection lost: %+v %v", c, err)
		}
	}
}

// A configuration file can select platforms before the database exists. That
// choice sets up the connections too, with or without the option.
func TestFreshStartSeedsConfiguredPlatforms(t *testing.T) {
	for _, selection := range []string{"codex", ""} {
		dir := t.TempDir()
		dbPath, configPath := filepath.Join(dir, "state.db"), filepath.Join(dir, "config.yaml")
		if err := os.WriteFile(configPath, []byte("version: 1\nsettings:\n  platforms.enabled: claudecode\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		start := func(wantExisted bool) {
			t.Helper()
			existed, err := existingInstallation(dbPath)
			if err != nil || existed != wantExisted {
				t.Fatalf("existing installation = %v, %v", existed, err)
			}
			core, err := state.Open(dbPath, server.ModuleSchemas()...)
			if err != nil {
				t.Fatal(err)
			}
			defer core.Close()
			if err := core.EnableFileConfig(t.Context(), configPath); err != nil {
				t.Fatal(err)
			}
			store, enabled, err := startupConnections(t.Context(), core, existed, selection, connectionConfigurations())
			if err != nil || !slices.Equal(enabled, []string{"claudecode"}) {
				t.Fatalf("%q existed=%v enabled %v, %v", selection, existed, enabled, err)
			}
			c, err := store.Read(t.Context())
			if err != nil || !c.OnboardingComplete || len(c.Connections) != 1 || c.Connections[0].Kind != "claudecode" || !c.Connections[0].Enabled {
				t.Fatalf("%q existed=%v saved %+v, %v", selection, existed, c, err)
			}
		}
		start(false)
		start(true)
	}
}

func TestStartupWithoutPlatformsFlag(t *testing.T) {
	core := statetest.Open(t, server.ModuleSchemas()...)
	store, _, err := startupConnections(t.Context(), core, false, " ", connectionConfigurations())
	if err != nil {
		t.Fatal(err)
	}
	if c, err := store.Read(t.Context()); err != nil || len(c.Connections) != 0 || c.OnboardingComplete {
		t.Fatalf("fresh start skipped onboarding: %+v %v", c, err)
	}

	core = statetest.Open(t, server.ModuleSchemas()...)
	if err := core.SetSetting(t.Context(), "platforms.enabled", "invalid"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := startupConnections(t.Context(), core, true, "", connectionConfigurations()); err == nil {
		t.Fatal("invalid saved selection accepted")
	}
	_ = core.Close()
	if _, _, err := startupConnections(t.Context(), core, true, "codex", connectionConfigurations()); err == nil {
		t.Fatal("unreadable connections accepted")
	}
}
