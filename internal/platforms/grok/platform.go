// Package grok runs an installed Grok CLI over ACP and imports its sessions. It
// always uses the user's own Grok configuration and sign-in.
package grok

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"

	"github.com/ocman/ocman/internal/platforms"
	acpexec "github.com/ocman/ocman/internal/platforms/acp"
	acpexecution "github.com/ocman/ocman/internal/platforms/acp/execution"
	"github.com/ocman/ocman/internal/state"
	log "github.com/sirupsen/logrus"
)

const ID = "grok"

// supervisorIdentity replaces older supervisors; see acpexecution.Config.
const supervisorIdentity = "2" // 2 claims sessions

// Platform reads history over ACP, because Grok's own files are undocumented.
// Ocman runs the sessions it started. A message continues any other.
type Platform struct {
	*acpexecution.Platform
	catalog *modelCatalog
}

var (
	_ platforms.Integration                = (*Platform)(nil)
	_ platforms.HistoryReader              = (*Platform)(nil)
	_ platforms.HistoryCommitObserver      = (*Platform)(nil)
	_ platforms.SessionIdentityProbe       = (*Platform)(nil)
	_ platforms.LifecycleReader            = (*Platform)(nil)
	_ platforms.SessionAccessReader        = (*Platform)(nil)
	_ platforms.LiveDirectoryCatalogReader = (*Platform)(nil)
	_ platforms.CachedSessionObserver      = (*Platform)(nil)
	_ platforms.CachedSessionAvailability  = (*Platform)(nil)
	_ platforms.ReloadIdleReader           = (*Platform)(nil)
	_ platforms.ConnectionInspector        = (*Platform)(nil)
	_ platforms.ModelCatalogRefresher      = (*Platform)(nil)
	_ platforms.WorktreeRuntimeReader      = (*Platform)(nil)
)

type Config struct {
	// Root is the Grok home, which must be the one the user's own CLI uses.
	Root, DataDir, Version string
	Skills                 map[string][]byte // added to the Grok home
	State                  *state.DB
	WaitForMCP             bool // server publishes the final listener outcome via SetMCPAddr
}

// DefaultHome is the directory the Grok CLI itself would use.
func DefaultHome() string {
	if home := os.Getenv("GROK_HOME"); home != "" {
		return home
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".grok")
}

func NewManaged(ctx context.Context, cfg Config) (*Platform, error) {
	cli := "grok"
	if path, err := exec.LookPath(cli); err == nil {
		cli = path
	}
	return newPlatform(ctx, cfg, cli, acpexec.Options{Command: launchCommand(cli), Version: cfg.Version, Env: childEnv(filepath.Clean(cfg.Root))})
}

func newPlatform(ctx context.Context, cfg Config, cli string, history acpexec.Options) (*Platform, error) {
	if cfg.State == nil || !filepath.IsAbs(cfg.DataDir) || !filepath.IsAbs(cfg.Root) {
		return nil, errors.New("owner state and absolute Grok home and Ocman data directories are required for Grok")
	}
	home, stateDir := filepath.Clean(cfg.Root), filepath.Join(cfg.DataDir, ID)
	// The home is the user's own, so Ocman never creates it.
	root, err := filepath.EvalSymlinks(home)
	if err != nil {
		return nil, fmt.Errorf("opening the Grok home (run Grok once to create it): %w", err)
	}
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		return nil, fmt.Errorf("preparing Grok state: %w", err)
	}
	if err := acpexec.SyncSkills(root, cfg.Skills); err != nil {
		log.WithError(err).Warn("installing Grok skills")
	}
	catalog := newModelCatalog(home)
	p, err := acpexecution.NewPlatform(ctx, acpexecution.Config{
		ID: ID, Name: platforms.DisplayName(ID), Identity: supervisorIdentity, CLI: cli, Root: root,
		StateDir: stateDir, DataDir: cfg.DataDir, Catalog: catalog, State: cfg.State, WaitForMCP: cfg.WaitForMCP,
		Args: func(cli string) []string { return providerCommand().Args(cli, home, stateDir) },
	}, acpexec.HistoryConfig{
		SourceKey: home,
		Options:   history,
		Prepare:   signIn,
		Busy:      heldElsewhere,
		Missing:   notFound,
		Origin:    origin,
	})
	if err != nil {
		return nil, err
	}
	return &Platform{Platform: p, catalog: catalog}, nil
}
