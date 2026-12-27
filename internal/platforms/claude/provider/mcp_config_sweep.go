package claudeprovider

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/ocman/ocman/internal/ocruntime"
)

// sharedMCPConfig names the per-session configs that supervisors launched by
// earlier versions keep beside the token file. Current ones write theirs to
// their own runtime directory.
var sharedMCPConfig = regexp.MustCompile(`^claude-mcp-[0-9a-f]{12}\.json$`)

// SweepMCPConfigs removes the token-bearing configs earlier versions left in
// dataDir. Those rewrote the file for every child they started, so one older
// than every Claude supervisor still running belongs to no live child.
func SweepMCPConfigs(ctx context.Context, dataDir, runtimes string) error {
	return sweepMCPConfigs(ctx, dataDir, runtimes, ocruntime.InstanceGone)
}

func sweepMCPConfigs(ctx context.Context, dataDir, runtimes string, gone func(context.Context, string, string) (bool, error)) error {
	entries, err := os.ReadDir(dataDir)
	if err != nil {
		return err
	}
	// A supervisor launching right now is covered by the same margin.
	oldest := time.Now().Add(-time.Hour)
	instances, err := os.ReadDir(runtimes)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	for _, instance := range instances {
		if !strings.HasPrefix(instance.Name(), PlatformID+"-") {
			continue
		}
		if stopped, err := gone(ctx, runtimes, instance.Name()); err == nil && stopped {
			continue
		}
		// The socket is bound once, before the first child starts.
		socket, err := os.Lstat(filepath.Join(runtimes, instance.Name(), "s"))
		if errors.Is(err, fs.ErrNotExist) {
			return nil // still starting; the next sweep decides
		}
		if err != nil {
			return err
		}
		if socket.ModTime().Before(oldest) {
			oldest = socket.ModTime()
		}
	}
	var failed error
	for _, entry := range entries {
		if !entry.Type().IsRegular() || !sharedMCPConfig.MatchString(entry.Name()) {
			continue
		}
		if info, err := entry.Info(); err == nil && info.ModTime().Before(oldest) {
			failed = errors.Join(failed, os.Remove(filepath.Join(dataDir, entry.Name())))
		}
	}
	return failed
}
