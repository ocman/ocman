// Package copilot runs an installed GitHub Copilot CLI over ACP and imports its
// sessions. It always uses the user's own Copilot configuration and sign-in.
package copilot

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

const ID = "copilot"

// supervisorIdentity replaces older supervisors; see acpexecution.Config.
const supervisorIdentity = "1"

// Platform reads history from Copilot's own session files, because the replay
// it offers over ACP has no times, images, reasoning or errors. Ocman runs the
// sessions it started. A message continues any other.
type Platform struct {
	*acpexecution.Platform
	catalog *modelCatalog
	history *historyReader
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
	_ platforms.ToolFreeHelper             = (*Platform)(nil)
	_ platforms.OpenCheckoutReader         = (*Platform)(nil)
)

type Config struct {
	// Root is the Copilot home, which must be the one the user's own CLI uses.
	Root, DataDir string
	Skills        map[string][]byte // added to the Copilot home
	State         *state.DB
	WaitForMCP    bool // server publishes the final listener outcome via SetMCPAddr
}

// DefaultHome is the directory the Copilot CLI itself would use.
func DefaultHome() string {
	if home := os.Getenv("COPILOT_HOME"); home != "" {
		return home
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".copilot")
}

// CheckHome refuses a connection whose directory no longer leads to the physical
// home it was saved with. Another home has other sessions, settings and sign-in.
func CheckHome(directory, saved string) error {
	current, err := filepath.EvalSymlinks(directory)
	if err != nil {
		return fmt.Errorf("opening the Copilot home: %w", err)
	}
	if current != saved {
		return fmt.Errorf("%s now leads to %s, but this connection was added for %s; restore it, or remove the connection and add GitHub Copilot again", directory, current, saved)
	}
	return nil
}

func NewManaged(ctx context.Context, cfg Config) (*Platform, error) {
	cli := "copilot"
	if path, err := exec.LookPath(cli); err == nil {
		cli = path
	}
	if cfg.State == nil || !filepath.IsAbs(cfg.DataDir) || !filepath.IsAbs(cfg.Root) {
		return nil, errors.New("owner state and absolute Copilot home and Ocman data directories are required for GitHub Copilot")
	}
	home, stateDir := filepath.Clean(cfg.Root), filepath.Join(cfg.DataDir, ID)
	// The home is the user's own, so Ocman never creates it.
	root, err := filepath.EvalSymlinks(home)
	if err != nil {
		return nil, fmt.Errorf("opening the Copilot home (run copilot once to create it): %w", err)
	}
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		return nil, fmt.Errorf("preparing GitHub Copilot state: %w", err)
	}
	if err := acpexec.SyncSkills(root, cfg.Skills); err != nil {
		log.WithError(err).Warn("installing GitHub Copilot skills")
	}
	catalog := newModelCatalog(root)
	history := &historyReader{home: home, root: root, stateDir: stateDir}
	p, err := acpexecution.NewPlatformWithHistory(ctx, acpexecution.Config{
		ID: ID, Name: platforms.DisplayName(ID), Identity: supervisorIdentity, CLI: cli, Root: root,
		StateDir: stateDir, DataDir: cfg.DataDir, Catalog: catalog, State: cfg.State, WaitForMCP: cfg.WaitForMCP,
		Args: func(cli string) []string { return providerCommand().Args(cli, root, stateDir) },
	}, history)
	if err != nil {
		return nil, err
	}
	return &Platform{Platform: p, catalog: catalog, history: history}, nil
}
