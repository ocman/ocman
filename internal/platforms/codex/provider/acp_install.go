package codexprovider

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	log "github.com/sirupsen/logrus"

	"github.com/ocman/ocman/internal/platforms"
	acpexec "github.com/ocman/ocman/internal/platforms/acp"
	"github.com/ocman/ocman/internal/providersupervisor"
)

// Remember the installation, not just the stable command path or CLI version.
// Package managers can repoint a symlink or replace a file in place.
type codexInstall struct {
	path string
	file os.FileInfo
}

func inspectCodexInstall(cli string) (codexInstall, error) {
	if cli == "" {
		// With no explicit CLI, the ACP adapter owns executable discovery.
		return codexInstall{}, nil
	}
	path, err := exec.LookPath(cli)
	if err != nil {
		return codexInstall{}, err
	}
	path, err = filepath.EvalSymlinks(path)
	if err != nil {
		return codexInstall{}, err
	}
	file, err := os.Stat(path)
	return codexInstall{path: path, file: file}, err
}

func (i codexInstall) same(other codexInstall) bool {
	if i.path != other.path {
		return false
	}
	if i.file == nil || other.file == nil {
		return i.file == nil && other.file == nil
	}
	return os.SameFile(i.file, other.file) && i.file.Size() == other.file.Size() && i.file.ModTime().Equal(other.file.ModTime())
}

func unavailableCodexInstall(err error) error {
	return providersupervisor.WithStatus(http.StatusServiceUnavailable,
		fmt.Errorf("the Codex installation is unavailable; finish installing Codex and retry: %w", err))
}

func (a *acpExecution) checkUpgradeIdle(ctx context.Context) error {
	busy := &platforms.BusyError{Message: "Codex was updated while work is still running. Let it finish or stop it, then retry."}
	a.mu.Lock()
	if a.leases != 0 || len(a.turns) != 0 || len(a.proofQueues) != 0 {
		a.mu.Unlock()
		return busy
	}
	for _, child := range a.children {
		if child.running {
			a.mu.Unlock()
			return busy
		}
	}
	var roots []string
	for id := range a.loaded {
		if !a.fresh[id] {
			roots = append(roots, id)
		}
	}
	a.mu.Unlock()
	for _, id := range roots {
		goal, err := a.goal(ctx, id)
		if err != nil && !errors.Is(notFound(err), platforms.ErrNotFound) {
			return fmt.Errorf("checking for active Codex goals before restarting after an update: %w", err)
		}
		if goalRuns(goal) {
			return busy
		}
	}
	return nil
}

func (a *acpExecution) adapterExecutable() string {
	if a.b.opts.ACPCommand.Executable != "" {
		return a.b.opts.ACPCommand.Executable
	}
	return "codex-acp"
}

// adapterReplaceable reports whether a newer adapter can take over now. The
// running one keeps working after an upgrade, so unlike a Codex CLI update
// this never refuses work: it waits until nothing would be lost. A thread
// without a turn exists only in the running adapter.
func (a *acpExecution) adapterReplaceable(ctx context.Context) bool {
	a.mu.Lock()
	for id := range a.loaded {
		if a.fresh[id] {
			a.mu.Unlock()
			return false
		}
	}
	a.mu.Unlock()
	return a.checkUpgradeIdle(ctx) == nil
}

const (
	adapterStartTimeout = 15 * time.Second
	adapterRetryAfter   = 5 * time.Minute // for an unchanged adapter that failed to start
)

// replaceAdapter moves to a newer adapter and returns the client to use. The
// old client is stopped only once the new one works and nothing runs on the
// old one; otherwise it stays in use. The caller holds startMu.
func (a *acpExecution) replaceAdapter(ctx context.Context, old *acpexec.Client, oldGeneration uint64, installed, adapter codexInstall) *acpexec.Client {
	if a.refused.same(adapter) && time.Since(a.refusedAt) < adapterRetryAfter {
		return old
	}
	if !a.adapterReplaceable(ctx) {
		return old
	}
	startCtx, cancel := context.WithTimeout(ctx, adapterStartTimeout)
	defer cancel()
	var generation atomic.Uint64
	next, err := a.dial(startCtx, &generation)
	if err != nil {
		if ctx.Err() == nil {
			a.refused, a.refusedAt = adapter, time.Now()
			log.WithError(err).Warn("codex: the upgraded ACP adapter does not start; keeping the running one")
		}
		return old
	}
	// Codex can continue a goal by itself while the new adapter starts.
	if !a.adapterReplaceable(ctx) {
		_ = next.Close()
		return old
	}
	a.retire(old, oldGeneration)
	generation.Store(a.nextGeneration())
	a.publish(next, generation.Load(), installed, adapter)
	return next
}

func codexUpgradeTurnError(err error, launch codexInstall, cli string) error {
	if err == nil || !strings.Contains(err.Error(), "code-mode host") || launch.path == "" {
		return err
	}
	if current, inspectErr := inspectCodexInstall(cli); inspectErr != nil || !launch.same(current) {
		return fmt.Errorf("the Codex installation changed during this turn; review any changes before retrying: %w", err)
	}
	return err
}
