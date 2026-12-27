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

// sharedMCPConfig names the per-session configs, and their interrupted atomic
// writes, that supervisors launched by earlier versions keep beside the token
// file. Current supervisors write theirs to MCPConfigDir.
var sharedMCPConfig = regexp.MustCompile(`^claude-mcp-[0-9a-f]{12}\.json(?:\.tmp[0-9]+)?$`)

// MCPConfigDir is where the supervisor with this spool keeps its children's
// configs: in its runtime directory, so they never outlive it. It exists from
// startup on, which tells SweepMCPConfigs that the supervisor writes no shared
// ones.
func MCPConfigDir(spool string) string { return filepath.Join(filepath.Dir(spool), "mcp") }

// SweepMCPConfigs removes the token-bearing configs earlier versions left in
// dataDir. Such a supervisor may replace any of them at any moment for a new
// child, so nothing is removed until all of them are confirmed gone. The files
// are chosen before that check, and recent ones are kept, so a supervisor that
// only becomes visible later cannot lose the config it just wrote.
func SweepMCPConfigs(ctx context.Context, dataDir, runtimes string) error {
	return sweepMCPConfigs(ctx, dataDir, runtimes, ocruntime.InstanceGone)
}

func sweepMCPConfigs(ctx context.Context, dataDir, runtimes string, gone func(context.Context, string, string) (bool, error)) error {
	entries, err := os.ReadDir(dataDir)
	if err != nil {
		return err
	}
	var stale []string
	for _, entry := range entries {
		if !entry.Type().IsRegular() || !sharedMCPConfig.MatchString(entry.Name()) {
			continue
		}
		if info, err := entry.Info(); err == nil && time.Since(info.ModTime()) > ocruntime.InstanceGrace {
			stale = append(stale, filepath.Join(dataDir, entry.Name()))
		}
	}
	instances, err := os.ReadDir(runtimes)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	for _, instance := range instances {
		if !strings.HasPrefix(instance.Name(), PlatformID+"-") {
			continue
		}
		if _, err := os.Lstat(MCPConfigDir(filepath.Join(runtimes, instance.Name(), "spool"))); err == nil {
			continue
		}
		if stopped, err := gone(ctx, runtimes, instance.Name()); err != nil || !stopped {
			return err
		}
	}
	var failed error
	for _, path := range stale {
		failed = errors.Join(failed, os.Remove(path))
	}
	return failed
}
