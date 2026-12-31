package app

import (
	"context"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/ocman/ocman/internal/hostsvc"
	"github.com/ocman/ocman/internal/platformconnections"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/platforms/antigravity"
	"github.com/ocman/ocman/internal/platforms/copilot"
	"github.com/ocman/ocman/internal/platforms/grok"
	"github.com/ocman/ocman/internal/platforms/junie"
	"github.com/ocman/ocman/internal/platforms/kiro"
	"github.com/ocman/ocman/internal/platformsettings"
	"github.com/ocman/ocman/internal/state"
	log "github.com/sirupsen/logrus"
)

// Snapshot before state.Open creates the schema, identity or startup settings.
func existingInstallation(path string) (bool, error) {
	info, err := os.Stat(path)
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return !info.IsDir() && info.Size() > 0, nil
}

func connectionConfigurations() map[string]hostsvc.ConnectionConfiguration {
	home, _ := os.UserHomeDir()
	config := os.Getenv("XDG_CONFIG_HOME")
	if config == "" {
		config = filepath.Join(home, ".config")
	}
	claude := os.Getenv("CLAUDE_CONFIG_DIR")
	defaultLogin := claude == ""
	if claude == "" {
		claude = filepath.Join(home, ".claude")
	}
	codex := os.Getenv("CODEX_HOME")
	if codex == "" {
		codex = filepath.Join(home, ".codex")
	}
	openCode := os.Getenv("OPENCODE_CONFIG_DIR")
	if openCode == "" {
		openCode = filepath.Join(config, "opencode")
	}
	configs := map[string]hostsvc.ConnectionConfiguration{
		"opencode":   {Label: "OpenCode", ExistingDirectory: openCode, SeparateConfiguration: true, IsolationNote: "Uses explicit native paths and credentials. Readiness requires native inspection."},
		"claudecode": {Label: "Claude Code", ExistingDirectory: claude, DefaultLogin: defaultLogin, SeparateConfiguration: true, IsolationNote: "Uses a dedicated CLAUDE_CONFIG_DIR. Native account inspection must confirm isolation."},
		"codex":      {Label: "Codex", ExistingDirectory: codex, SeparateConfiguration: true, IsolationNote: "Uses a dedicated CODEX_HOME. Native account inspection must confirm isolation."},
	}
	// agy cannot pin an account, so Antigravity offers only the current sign-in.
	if dir := antigravity.DefaultDataDir(); filepath.IsAbs(dir) {
		configs[antigravity.ID] = hostsvc.ConnectionConfiguration{Label: platforms.DisplayName(antigravity.ID), ExistingDirectory: filepath.Clean(dir),
			IsolationNote: "Uses the machine's current agy sign-in. Separate accounts are not supported."}
	}
	// Grok always runs with the user's own configuration and sign-in.
	if dir := grok.DefaultHome(); filepath.IsAbs(dir) {
		configs[grok.ID] = hostsvc.ConnectionConfiguration{Label: platforms.DisplayName(grok.ID), ExistingDirectory: filepath.Clean(dir),
			IsolationNote: "Uses the machine's own Grok configuration and sign-in. Separate accounts are not supported."}
	}
	// So does Junie.
	if dir := junie.DefaultHome(); filepath.IsAbs(dir) {
		configs[junie.ID] = hostsvc.ConnectionConfiguration{Label: platforms.DisplayName(junie.ID), ExistingDirectory: filepath.Clean(dir),
			IsolationNote: "Uses the machine's own Junie configuration and sign-in. Separate accounts are not supported."}
	}
	// So does Kiro.
	if dir := kiro.DefaultHome(); filepath.IsAbs(dir) {
		configs[kiro.ID] = hostsvc.ConnectionConfiguration{Label: platforms.DisplayName(kiro.ID), ExistingDirectory: filepath.Clean(dir),
			IsolationNote: "Uses the machine's own Kiro configuration and sign-in. Separate accounts are not supported."}
	}
	// GitHub Copilot does too.
	if dir := copilot.DefaultHome(); filepath.IsAbs(dir) {
		configs[copilot.ID] = hostsvc.ConnectionConfiguration{Label: platforms.DisplayName(copilot.ID), ExistingDirectory: filepath.Clean(dir),
			IsolationNote: "Uses the machine's own GitHub Copilot configuration and sign-in. Separate accounts are not supported."}
	}
	return configs
}

// startupConnections loads the saved connections, creating them on the first
// start. The deprecated -platforms selection only fills in that first set when
// nothing was selected before, so headless installs can start without
// onboarding and an upgrade keeps the stored selection. Once connections are
// saved, neither the option nor the retired platform setting has any effect.
// It also returns the enabled platform kinds.
func startupConnections(ctx context.Context, db *state.DB, existed bool, selection string, configs map[string]hostsvc.ConnectionConfiguration) (*platformconnections.Store, []string, error) {
	flagged := strings.TrimSpace(selection) != ""
	store := connectionStore(db, configs)
	collection, err := store.Read(ctx)
	if err != nil {
		return nil, nil, err
	}
	if collection.Initialized {
		if flagged {
			log.Warn("ignoring deprecated -platforms (OCMAN_PLATFORMS, startup.platforms): connections are already set up; manage them in Settings → Platform connections and remove the option")
		}
		kinds := map[string]bool{}
		for _, c := range collection.Connections {
			if c.Enabled && !c.Removed {
				kinds[c.Kind] = true
			}
		}
		return store, slices.Sorted(maps.Keys(kinds)), nil
	}
	stored, saved, err := platformsettings.Saved(ctx, db)
	if err != nil {
		return nil, nil, fmt.Errorf("loading platform settings: %w", err)
	}
	switch {
	case saved:
		if flagged {
			log.Warn("ignoring deprecated -platforms (OCMAN_PLATFORMS, startup.platforms): keeping the platforms already selected in Settings or the configuration file; remove the option")
		}
		// On a fresh database the choice comes from the configuration file.
		selection, existed = strings.Join(stored, ","), true
	case flagged:
		log.Warn("-platforms (OCMAN_PLATFORMS, startup.platforms) is deprecated: using it once to create the initial platform connections; remove the option after this start")
		existed = true
	default:
		selection = platformsettings.Default
	}
	enabled, err := selectedPlatforms(selection)
	if err != nil {
		return nil, nil, err
	}
	store, err = initializeConnections(ctx, db, existed, enabled, configs)
	return store, slices.Sorted(maps.Keys(enabled)), err
}

func connectionStore(db *state.DB, configs map[string]hostsvc.ConnectionConfiguration) *platformconnections.Store {
	return platformconnections.New(db).WithAntigravityDirectory(configs[antigravity.ID].ExistingDirectory).
		WithGrokDirectory(configs[grok.ID].ExistingDirectory).
		WithJunieDirectory(configs[junie.ID].ExistingDirectory).
		WithKiroDirectory(configs[kiro.ID].ExistingDirectory).
		WithCopilotDirectory(configs[copilot.ID].ExistingDirectory)
}

func initializeConnections(ctx context.Context, db *state.DB, existed bool, enabled map[string]bool, configs map[string]hostsvc.ConnectionConfiguration) (*platformconnections.Store, error) {
	store := connectionStore(db, configs)
	seed := platformconnections.Seed{ExistingInstallation: existed}
	if existed {
		kinds := map[string]bool{}
		for kind := range enabled {
			kinds[kind] = true
		}
		scopes, err := db.SessionReferenceScopes(ctx)
		if err != nil {
			return nil, err
		}
		for _, scope := range scopes {
			if _, ok := configs[scope]; ok {
				kinds[scope] = true
			}
		}
		def, _, err := db.GetSetting(ctx, state.DefaultPlatformSetting)
		if err != nil {
			return nil, err
		}
		var selected []string
		for kind, on := range enabled {
			if on {
				selected = append(selected, kind)
			}
		}
		if def == "" {
			def = state.PickEnabledPlatform("opencode", selected)
		}
		if _, ok := configs[def]; ok {
			kinds[def] = true
			seed.DefaultKind = def
		}
		ordered := make([]string, 0, len(kinds))
		for kind := range kinds {
			ordered = append(ordered, kind)
		}
		sort.Strings(ordered)
		for _, kind := range ordered {
			config := configs[kind]
			seed.Connections = append(seed.Connections, platformconnections.Input{Kind: kind, Name: config.Label, Configuration: "existing", Directory: config.ExistingDirectory, Enabled: enabled[kind]})
		}
	}
	_, err := store.Initialize(ctx, seed)
	return store, err
}
