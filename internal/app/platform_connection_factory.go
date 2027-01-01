package app

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/hostsvc"
	"github.com/ocman/ocman/internal/hostsvc/local"
	"github.com/ocman/ocman/internal/ocruntime"
	"github.com/ocman/ocman/internal/opencodeskills"
	"github.com/ocman/ocman/internal/platformconnections"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/platforms/antigravity"
	claudecode "github.com/ocman/ocman/internal/platforms/claude/transport"
	codextransport "github.com/ocman/ocman/internal/platforms/codex/transport"
	"github.com/ocman/ocman/internal/platforms/copilot"
	"github.com/ocman/ocman/internal/platforms/grok"
	"github.com/ocman/ocman/internal/platforms/junie"
	"github.com/ocman/ocman/internal/platforms/kiro"
	ocapi "github.com/ocman/ocman/internal/platforms/opencode/api"
	ocv2 "github.com/ocman/ocman/internal/platforms/opencode/apiv2"
	opencode "github.com/ocman/ocman/internal/platforms/opencode/provider"
	"github.com/ocman/ocman/internal/pricing"
	"github.com/ocman/ocman/internal/state"
	log "github.com/sirupsen/logrus"
)

type connectionFactory struct {
	state                        *state.DB
	dataDir, mcpAddr, openCodeDB string
	legacyAuth                   ocapi.Auth
	blockedKinds                 map[string]bool
	buildErrors                  map[string]error
	reloadPending                func(string) bool
	runtimeBuilder               func(ocruntime.NativeConnectionConfig, ocapi.Auth) (ocruntime.Runtime, error)
	adapterBuilder               func(platformconnections.Connection, opencode.ConnectionConfig) (*opencode.Adapter, error)
}

func (f connectionFactory) build(ctx context.Context, c platformconnections.Connection) (platforms.Integration, error) {
	if legacy := legacyPlatforms[c.Kind]; c.LegacyKind != "" && legacy != nil {
		p := legacy(ctx, f.state, f.legacyAuth)
		if p == nil {
			return nil, platformconnections.ErrUnavailable
		}
		return p, nil
	}
	p, err := f.buildNamed(ctx, c)
	if err != nil {
		return nil, err
	}
	if _, ok := p.(platforms.ConnectionInspector); !ok {
		if closer, ok := p.(interface{ Close() }); ok {
			closer.Close()
		}
		return nil, fmt.Errorf("%w: named integration has no native account inspector", platforms.ErrUnsupported)
	}
	return p, nil
}

func (f connectionFactory) buildNamed(ctx context.Context, c platformconnections.Connection) (platforms.Integration, error) {
	switch c.Kind {
	case "claudecode":
		return claudecode.NewConnection(ctx, c, f.dataDir, f.state, skillCatalog, f.mcpAddr, pricing.Load())
	case "codex":
		p := codextransport.New(ctx, codextransport.Config{Pricing: pricing.Load(), State: f.state, DataDir: f.dataDir, Version: version, Skills: skillCatalog, WaitForMCP: true, Connection: &codextransport.ConnectionConfig{ID: c.ID, Home: c.Directory}})
		if p == nil {
			return nil, platformconnections.ErrUnavailable
		}
		return p, nil
	case "opencode":
		return f.openCode(ctx, c)
	case antigravity.ID:
		// agy cannot pin an account: the connection reuses the owner's native
		// store and sign-in. Its private execution store stays under dataDir.
		return managedAntigravity(ctx, f.state, c.Directory, f.dataDir)
	case grok.ID:
		p, err := grok.NewManaged(ctx, grok.Config{Root: c.Directory, DataDir: f.dataDir, State: f.state, Version: version, Skills: skillCatalog, WaitForMCP: true})
		if err != nil {
			return nil, err
		}
		return p, nil
	case junie.ID:
		p, err := junie.NewManaged(ctx, junie.Config{Root: c.Directory, DataDir: f.dataDir, State: f.state, Version: version, Skills: skillCatalog, WaitForMCP: true})
		if err != nil {
			return nil, err
		}
		return p, nil
	case kiro.ID:
		// Everything uses the physical home that was checked, not a path to it.
		saved, err := platformconnections.New(f.state).NativeDirectory(ctx, c.ID)
		if err != nil {
			return nil, err
		}
		if err := kiro.CheckHome(saved); err != nil {
			return nil, err
		}
		p, err := kiro.NewManaged(ctx, kiro.Config{Root: saved, DataDir: f.dataDir, State: f.state, Version: version, Skills: skillCatalog, WaitForMCP: true})
		if err != nil {
			return nil, err
		}
		return p, nil
	case copilot.ID:
		// As for Kiro, a changed link must not switch the connection to another home.
		saved, err := platformconnections.New(f.state).NativeDirectory(ctx, c.ID)
		if err != nil {
			return nil, err
		}
		if err := copilot.CheckHome(c.Directory, saved); err != nil {
			return nil, err
		}
		p, err := copilot.NewManaged(ctx, copilot.Config{Root: saved, DataDir: f.dataDir, State: f.state, Skills: skillCatalog, WaitForMCP: true})
		if err != nil {
			return nil, err
		}
		return p, nil
	default:
		return nil, platformconnections.ErrInvalid
	}
}

func (f connectionFactory) openCodeConfig(c platformconnections.Connection) ocruntime.NativeConnectionConfig {
	base := filepath.Join(f.dataDir, "platform-connections", c.ID, "native")
	cfg := ocruntime.NativeConnectionConfig{DBPath: filepath.Join(base, "data", "opencode", "opencode.db"), ConfigDir: c.Directory, DataDir: filepath.Join(base, "data"), StateDir: filepath.Join(base, "state"), CacheDir: filepath.Join(base, "cache"), RuntimeDir: filepath.Join(base, "runtime"), Executable: "opencode"}
	// Retain the original physical history and credential source for the migrated
	// existing account. New isolated accounts always use connection-owned paths.
	if c.LegacyKind == "opencode" && f.openCodeDB != "" {
		cfg.DBPath = f.openCodeDB
		if absolute, err := filepath.Abs(cfg.DBPath); err == nil {
			cfg.DBPath = absolute
		}
		home, _ := os.UserHomeDir()
		cfg.DataDir = os.Getenv("XDG_DATA_HOME")
		if cfg.DataDir == "" {
			cfg.DataDir = filepath.Join(home, ".local", "share")
		}
		cfg.StateDir = os.Getenv("XDG_STATE_HOME")
		if cfg.StateDir == "" {
			cfg.StateDir = filepath.Join(home, ".local", "state")
		}
		cfg.CacheDir = os.Getenv("XDG_CACHE_HOME")
		if cfg.CacheDir == "" {
			cfg.CacheDir = filepath.Join(home, ".cache")
		}
	}
	return cfg
}

func (f connectionFactory) openCode(ctx context.Context, c platformconnections.Connection) (platforms.Integration, error) {
	cfg := f.openCodeConfig(c)
	store, err := platformconnections.NewRuntimeStore(ctx, f.state, c)
	if err != nil {
		return nil, err
	}
	if c.LegacyKind == "opencode" {
		// Reject an unusable machine database before writing skills or starting
		// a server. Private databases are created by their first server instead.
		database, err := openOpenCodeDB(ctx, cfg.DBPath)
		if err != nil {
			return nil, err
		}
		if err := database.Close(); err != nil {
			return nil, err
		}
		if cfg.RuntimeDir, err = f.inheritManagedOpenCode(ctx, store, cfg); err != nil {
			return nil, err
		}
	}
	if err := os.MkdirAll(cfg.RuntimeDir, 0o700); err != nil {
		return nil, err
	}
	auth, err := f.connectionAuth(ctx, c)
	if err != nil {
		return nil, err
	}
	var runtime ocruntime.Runtime
	if f.runtimeBuilder != nil {
		runtime, err = f.runtimeBuilder(cfg, auth)
	} else {
		runtime, err = ocruntime.NewNativeConnectionRuntime(cfg, auth)
	}
	if err != nil {
		return nil, err
	}
	var discovery *opencode.Discovery
	deps := local.Deps{Runtime: runtime, ManagedStore: connectionManagedStore{store}, OpenCodeAuth: func() ocapi.Auth { return auth }, SetMachineServer: func(port string) {
		if discovery != nil {
			discovery.SetMachineServer(port)
		}
	}, SetMachineServerStopped: func(stopped bool) {
		if discovery != nil {
			discovery.SetMachineServerStopped(stopped)
		}
	}}
	var host *local.Host
	shared := c.LegacyKind == "opencode" && sharesServiceDB(cfg.DBPath)
	// Provision once per connection build, or on its first managed launch if
	// it started on the shared service. A restart of an already provisioned
	// server must not depend on rewriting skills after the old server stops.
	var skillMu sync.Mutex
	skillsPrepared := false
	prepareSkills := func() error {
		skillMu.Lock()
		defer skillMu.Unlock()
		if skillsPrepared {
			return nil
		}
		if err := opencodeskills.InstallAt(cfg.DataDir, cfg.ConfigDir, skillCatalog); c.LegacyKind != "" && errors.Is(err, opencodeskills.ErrUserOwned) {
			// The machine's own configuration keeps working without the skills.
			log.WithError(err).WithFields(log.Fields{"platform": c.ID, "platform_type": c.Kind}).Warn("bundled OpenCode skills not installed")
		} else if err != nil {
			return fmt.Errorf("provisioning bundled OpenCode skills: %w", err)
		}
		skillsPrepared = true
		return nil
	}
	if shared {
		deps.OpenCodeService = ocv2.RunningService
		deps.OpenCodeRoot = cfg.RuntimeDir
		deps.PrepareOpenCodeLaunch = prepareSkills
		host = local.New(deps)
	} else {
		if err := prepareSkills(); err != nil {
			return nil, err
		}
		host, err = local.NewOpenCodeConnection(deps, cfg.RuntimeDir)
	}
	if err != nil {
		return nil, err
	}
	// Bootstrapping the private native database runs only its server, never an
	// agent or model. The adapter subsequently opens that database read-only.
	result, err := host.EnsureProjectOpencode(ctx, hostsvc.EnsureProjectOpencodeRequest{ProjectDir: cfg.RuntimeDir})
	if err != nil {
		host.Finalize()
		return nil, err
	}
	if shared && !result.Launched && result.Runtime.Kind != ocruntime.KindService {
		if err := prepareSkills(); err != nil {
			host.Finalize()
			return nil, err
		}
	}
	var adapter *opencode.Adapter
	var legacyDB *db.DB
	if c.LegacyKind == "opencode" {
		legacyDB, err = openOpenCodeDB(ctx, cfg.DBPath)
		if err == nil {
			adapter = opencode.New(legacyDB, f.state, pricing.Load(), auth)
		}
	} else {
		config := opencode.ConnectionConfig{Native: cfg, Favorites: f.state, Pricing: pricing.Load(), Auth: auth}
		if f.adapterBuilder != nil {
			adapter, err = f.adapterBuilder(c, config)
		} else {
			adapter, err = opencode.NewConnection(c, config)
		}
	}
	if err != nil {
		host.Finalize()
		return nil, err
	}
	discovery, _ = adapter.InstancePorts().(*opencode.Discovery)
	if discovery != nil {
		discovery.SetMachineServer(fmt.Sprint(result.Port()))
	}
	return &openCodeConnection{Adapter: adapter, host: host, legacyDB: legacyDB}, nil
}

// inheritManagedOpenCode returns the runtime root for the machine connection.
// Before connections, ocman recorded its server for this database under a
// machine-wide root. Take that record over, so the server is reused, or stopped
// before its replacement starts: two servers must never share a database.
func (f connectionFactory) inheritManagedOpenCode(ctx context.Context, store *platformconnections.RuntimeStore, cfg ocruntime.NativeConnectionConfig) (string, error) {
	managed := connectionManagedStore{store}
	roots := []string{cfg.RuntimeDir, local.OpenCodeMachineRoot(cfg.DBPath)}
	if sharesServiceDB(cfg.DBPath) {
		roots = append(roots, local.OpenCodeMachineRoot(""))
	}
	for _, root := range roots {
		if _, found, err := managed.Get(ctx, root); err != nil || found {
			return root, err
		}
	}
	for _, root := range roots[1:] {
		if moved, err := store.TakeOverManagedOpencode(ctx, root, ocruntime.KindNativeTmux); err != nil || moved {
			return root, err
		}
	}
	return cfg.RuntimeDir, nil
}

// openOpenCodeDB rejects a database without OpenCode's tables: the file can
// exist before OpenCode has created any.
func openOpenCodeDB(ctx context.Context, path string) (*db.DB, error) {
	database, err := db.Open(path)
	if err != nil {
		return nil, err
	}
	ready, err := database.HasOpenCodeSchema(ctx)
	if err == nil && !ready {
		err = fmt.Errorf("OpenCode database at %s has no OpenCode schema; run OpenCode once, then restart ocman", path)
	}
	if err != nil {
		_ = database.Close()
		return nil, err
	}
	return database, nil
}

func (f connectionFactory) connectionAuth(ctx context.Context, c platformconnections.Connection) (ocapi.Auth, error) {
	if c.LegacyKind == "opencode" {
		if f.legacyAuth.Enabled() {
			return f.legacyAuth, nil
		}
		shared := sharesServiceDB(f.openCodeConfig(c).DBPath)
		password, err := startupOpenCodePassword(ctx, f.state, "", shared)
		auth := ocapi.New(password)
		if shared {
			auth = auth.WithRegisteredService()
		}
		return auth, err
	}
	key := "platform-connection." + c.ID + ".server-password"
	password, ok, err := f.state.GetSecretSetting(ctx, key)
	if err != nil {
		return ocapi.Auth{}, err
	}
	if ok {
		return ocapi.New(password), nil
	}
	var secret [32]byte
	if _, err := rand.Read(secret[:]); err != nil {
		return ocapi.Auth{}, err
	}
	password = hex.EncodeToString(secret[:])
	if err := f.state.SetSecretSetting(ctx, key, password); err != nil {
		return ocapi.Auth{}, err
	}
	return ocapi.New(password), nil
}

type openCodeConnection struct {
	*opencode.Adapter
	host     *local.Host
	legacyDB *db.DB
}

func (p *openCodeConnection) Close() {
	p.host.Finalize()
	_ = p.CloseConnection()
	if p.legacyDB != nil {
		_ = p.legacyDB.Close()
	}
}
func (p *openCodeConnection) HostServices() hostsvc.PlatformServices {
	return hostsvc.PlatformServices{Runtime: p, Namer: p, Restart: p}
}

func (p *openCodeConnection) EnsureRuntime(ctx context.Context, dir string) (*hostsvc.EnsureRuntimeResult, error) {
	return p.host.EnsureProjectOpencode(ctx, hostsvc.EnsureProjectOpencodeRequest{ProjectDir: dir})
}

// RestartRuntime restarts this connection's server. On the shared database a
// running background service replaces ocman's own server.
func (p *openCodeConnection) RestartRuntime(ctx context.Context, dir string, interrupt bool) (*hostsvc.EnsureRuntimeResult, error) {
	req := hostsvc.EnsureProjectOpencodeRequest{ProjectDir: dir}
	if interrupt {
		return p.host.RestartProjectOpencode(ctx, req)
	}
	return p.host.RestartIdleProjectOpencode(ctx, req)
}

func (p *openCodeConnection) WorktreeName(ctx context.Context, dir, prompt string) (string, error) {
	runtime, err := p.EnsureRuntime(ctx, dir)
	if err != nil {
		return "", err
	}
	return p.Adapter.WorktreeName(ctx, runtime.Port(), dir, prompt)
}

func (p *openCodeConnection) RunToolFreeHelper(ctx context.Context, req platforms.ToolFreeHelperRequest) (*platforms.ToolFreeHelperResult, error) {
	runtime, err := p.EnsureRuntime(ctx, req.Directory)
	if err != nil {
		return nil, err
	}
	return p.Adapter.RunToolFreeHelper(ctx, runtime.Port(), req)
}

func (p *openCodeConnection) CleanToolFreeHelper(ctx context.Context, id string) error {
	runtime, err := p.EnsureRuntime(ctx, "")
	if err != nil {
		return err
	}
	return p.Adapter.CleanToolFreeHelper(ctx, runtime.Port(), id)
}
