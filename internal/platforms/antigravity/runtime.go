package antigravity

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sync"

	"github.com/ocman/ocman/internal/platforms"
	acpexec "github.com/ocman/ocman/internal/platforms/acp"
	acpexecution "github.com/ocman/ocman/internal/platforms/acp/execution"
	antigravityhistory "github.com/ocman/ocman/internal/platforms/antigravity/history"
	"github.com/ocman/ocman/internal/state"
	log "github.com/sirupsen/logrus"
)

// supervisorIdentity replaces older supervisors; see acpexecution.Config.
const supervisorIdentity = "4"

type Config struct {
	WaitForMCP             bool // server publishes the final listener outcome via SetMCPAddr
	Skills                 map[string][]byte
	Root, DataDir, Version string
	State                  *state.DB
}

// runtime adds the bookkeeping of Antigravity's two history stores.
type runtime struct {
	*acpexecution.Runtime
	// standalone is the configured standalone path, cleaned but not
	// symlink-resolved, so it stays stable when a link's target changes.
	standalone   string
	mu           sync.Mutex
	historyState platforms.HistoryStateStore
}

type historyStamper = func(string) (acpexec.HistoryStamp, bool)

// newACPHistoryReader builds the ACP history reader for external sessions.
// Tests replace it so unit tests never launch a real agy binary.
var newACPHistoryReader = func(cli, standaloneRoot, version string, stamp historyStamper) *acpexec.HistoryReader {
	if cli == "" || !filepath.IsAbs(standaloneRoot) {
		return nil
	}
	clean := filepath.Clean(standaloneRoot)
	return acpexec.NewHistoryReader(acpexec.HistoryConfig{
		PlatformID: ID,
		SourceKey:  clean,
		Name:       "Antigravity",
		Stamp:      stamp,
		Options: acpexec.Options{
			Command: acpexec.Command{
				Executable: cli,
				Args:       []string{"acp", "--gemini-dir", filepath.Dir(clean), "--app-data-dir", filepath.Base(clean)},
			},
			Version: version,
		},
	})
}

func NewManaged(ctx context.Context, cfg Config) (*Platform, error) {
	if cfg.State == nil || !filepath.IsAbs(cfg.DataDir) {
		return nil, errors.New("owner state and an absolute Ocman data directory are required for Antigravity")
	}
	p, err := New(cfg.Root)
	if err != nil {
		return nil, err
	}
	stateDir := filepath.Join(cfg.DataDir, "antigravity")
	native := filepath.Join(stateDir, "native", "antigravity-cli")
	if err := os.MkdirAll(native, 0o700); err != nil {
		return nil, fmt.Errorf("preparing private Antigravity runtime: %w", err)
	}
	dataRoot, err := filepath.EvalSymlinks(cfg.DataDir)
	if err != nil {
		return nil, err
	}
	privateRoot, err := filepath.EvalSymlinks(native)
	if err != nil {
		return nil, err
	}
	if privateRoot != filepath.Join(dataRoot, "antigravity", "native", "antigravity-cli") {
		return nil, errors.New("private Antigravity runtime must not use a symlink")
	}
	if cfg.Skills != nil {
		config := filepath.Join(filepath.Dir(privateRoot), "config")
		if err := os.Mkdir(config, 0700); err != nil && !errors.Is(err, os.ErrExist) {
			log.WithError(err).Warn("preparing Antigravity skill directory")
		} else if info, err := os.Lstat(config); err != nil || !info.IsDir() {
			log.WithError(err).WithField("path", config).Warn("skipping unsafe Antigravity skill directory")
		} else if err := acpexec.SyncSkills(config, cfg.Skills); err != nil {
			log.WithError(err).Warn("installing Antigravity skills")
		}
	}
	p.owned, err = antigravityhistory.NewIndex(native)
	if err != nil {
		return nil, err
	}
	source, err := p.owned.HistoryIdentity(ctx)
	if err != nil {
		return nil, err
	}
	cli := "agy"
	resolvedCLI := ""
	if path, err := exec.LookPath(cli); err == nil {
		cli = path
		resolvedCLI = path
	}
	if newACPHistoryReader != nil && resolvedCLI != "" {
		externalID, err := p.external.HistoryIdentity(ctx)
		if err != nil {
			return nil, err
		}
		p.acpExternal = newACPHistoryReader(resolvedCLI, externalID.SourceKey, cfg.Version, func(id string) (acpexec.HistoryStamp, bool) {
			version, modified, ok := p.external.TranscriptStamp(id)
			return acpexec.HistoryStamp{Version: version, UpdatedAt: modified}, ok
		})
	}
	execution, err := acpexecution.New(ctx, acpexecution.Config{
		ID: ID, Name: "Antigravity", Identity: supervisorIdentity, CLI: cli, Root: source.SourceKey,
		StateDir: stateDir, DataDir: cfg.DataDir, Catalog: p.catalog, State: cfg.State, WaitForMCP: cfg.WaitForMCP,
		Args: func(cli string) []string {
			return []string{"--agy", cli, "--agy-root", source.SourceKey, "--agy-state", stateDir}
		},
	})
	if err != nil {
		return nil, err
	}
	p.Runtime = execution
	p.runtime = &runtime{Runtime: execution, standalone: filepath.Clean(cfg.Root)}
	return p, nil
}

func (p *Platform) Close() {
	p.Runtime.Close()
	// History reads may still run after Close; they only stop caching copies.
	_ = p.external.Close()
	if p.acpExternal != nil {
		_ = p.acpExternal.Close()
	}
	if p.owned != nil {
		_ = p.owned.Close()
	}
}
