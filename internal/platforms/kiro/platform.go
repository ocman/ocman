// Package kiro runs an installed Kiro CLI over ACP and imports its sessions. It
// always uses the user's own Kiro configuration and sign-in.
package kiro

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	acpexec "github.com/ocman/ocman/internal/platforms/acp"
	acpexecution "github.com/ocman/ocman/internal/platforms/acp/execution"
	"github.com/ocman/ocman/internal/state"
	log "github.com/sirupsen/logrus"
)

const ID = "kiro"

// supervisorIdentity replaces older supervisors; see acpexecution.Config.
const supervisorIdentity = "1"

// Platform reads history over ACP, because Kiro says not to depend on its files.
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
	// Root is the Kiro home, which must be the one the user's own CLI uses.
	Root, DataDir, Version string
	Skills                 map[string][]byte // added to the Kiro home
	State                  *state.DB
	WaitForMCP             bool // server publishes the final listener outcome via SetMCPAddr
}

// standardHome is where Kiro keeps its data unless KIRO_HOME says otherwise.
func standardHome() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".kiro")
}

// DefaultHome is the directory the Kiro CLI itself would use. Like the CLI, it
// ignores a KIRO_HOME that is relative or that contains the user's home.
func DefaultHome() string {
	standard, home := standardHome(), os.Getenv("KIRO_HOME")
	if standard == "" || !filepath.IsAbs(home) {
		return standard
	}
	if rel, err := filepath.Rel(home, filepath.Dir(standard)); err != nil || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))) {
		return standard
	}
	return home
}

// CheckHome refuses the home saved with a connection once the CLI uses another,
// which can have a different sign-in and different permission rules.
func CheckHome(saved string) error {
	if current := DefaultHome(); !sameDirectory(saved, current) {
		return fmt.Errorf("the Kiro CLI now uses %s, but this connection was added for %s; set KIRO_HOME to that directory, or remove the connection and add Kiro again", current, saved)
	}
	return nil
}

func NewManaged(ctx context.Context, cfg Config) (*Platform, error) {
	cli := cliName
	if path, err := exec.LookPath(cli); err == nil {
		cli = path
	}
	return newPlatform(ctx, cfg, cli, acpexec.Options{Command: launchCommand(cli), Version: cfg.Version, Env: childEnv(filepath.Clean(cfg.Root))})
}

func newPlatform(ctx context.Context, cfg Config, cli string, history acpexec.Options) (*Platform, error) {
	if cfg.State == nil || !filepath.IsAbs(cfg.DataDir) || !filepath.IsAbs(cfg.Root) {
		return nil, errors.New("owner state and absolute Kiro home and Ocman data directories are required for Kiro")
	}
	home, stateDir := filepath.Clean(cfg.Root), filepath.Join(cfg.DataDir, ID)
	// The home is the user's own, so Ocman never creates it.
	root, err := filepath.EvalSymlinks(home)
	if err != nil {
		return nil, fmt.Errorf("opening the Kiro home (run Kiro once to create it): %w", err)
	}
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		return nil, fmt.Errorf("preparing Kiro state: %w", err)
	}
	if err := acpexec.SyncSkills(root, cfg.Skills); err != nil {
		log.WithError(err).Warn("installing Kiro skills")
	}
	catalog := newModelCatalog(home)
	p, err := acpexecution.NewPlatform(ctx, acpexecution.Config{
		ID: ID, Name: platforms.DisplayName(ID), Identity: supervisorIdentity, CLI: cli, Root: root,
		StateDir: stateDir, DataDir: cfg.DataDir, Catalog: catalog, State: cfg.State, WaitForMCP: cfg.WaitForMCP,
		Args: func(cli string) []string { return providerCommand().Args(cli, home, stateDir) },
	}, acpexec.HistoryConfig{
		SourceKey:  home,
		Options:    history,
		Prepare:    checkReady,
		Origin:     origin,
		Include:    localSession,
		ListedOnly: true,
	})
	if err != nil {
		return nil, err
	}
	return &Platform{Platform: p, catalog: catalog}, nil
}

// WorktreeRuntimeSessions also asks Kiro for its sessions, as the shared one
// does. A signed-out Kiro offers no list, which must not block the removal of
// every worktree, so only the sessions Ocman recorded count then.
func (p *Platform) WorktreeRuntimeSessions(ctx context.Context) ([]db.Session, error) {
	rows, err := p.Platform.WorktreeRuntimeSessions(ctx)
	if !errors.Is(err, platforms.ErrUnsupported) {
		return rows, err
	}
	if rows, err = p.ManagedSessions(ctx); err != nil {
		return nil, err
	}
	seen := make(map[string]bool, len(rows))
	return slices.DeleteFunc(rows, func(row db.Session) bool {
		known := seen[row.ID]
		seen[row.ID] = true
		return known
	}), nil
}
