package ocruntime

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"

	"github.com/ocman/ocman/internal/tmux"
)

// instanceName is the exact shape Launch gives an instance directory:
// platform, root hash, launch identity and nonce. Nothing else is deleted.
var instanceName = regexp.MustCompile(`^[a-zA-Z0-9_-]+-[0-9a-f]{12}-(?:0|[0-9a-f]{6})-[0-9a-f]{12}$`)

const (
	// InstanceGrace protects a supervisor that is still launching: its directory
	// exists before its tmux session, its socket and its managed row.
	InstanceGrace = time.Hour
	discardWait   = time.Second
)

// Discard removes the directory of a stopped instance, with its spooled
// conversation content. The caller has already dropped its managed row. A
// supervisor that is not confirmed gone within a moment keeps its directory;
// SweepInstances takes it later.
func (r *BackendRuntime) Discard(ctx context.Context, inst *Instance) error {
	if inst == nil || inst.Kind != KindProviderTmux || !strings.HasPrefix(inst.ID, r.PlatformID+"-") ||
		inst.Endpoint != "unix://"+filepath.Join(r.Directory, inst.ID, "s") {
		return fmt.Errorf("not an instance directory of this runtime")
	}
	ctx, cancel := context.WithTimeout(ctx, discardWait)
	defer cancel()
	for {
		removed, err := removeInstance(ctx, r.Directory, inst.ID, r.alive)
		if err != nil || removed {
			return err
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("supervisor %s is still running", inst.ID)
		case <-time.After(20 * time.Millisecond):
		}
	}
}

// SweepInstances removes instance directories below directory that no managed
// row names and whose supervisor is confirmed gone. Every platform and account
// shares the directory, so managed must hold the runtime IDs of all of them.
func SweepInstances(ctx context.Context, directory string, managed map[string]bool) (int, error) {
	return sweepInstances(ctx, directory, managed, tmux.HasManagedSession)
}

func sweepInstances(ctx context.Context, directory string, managed map[string]bool, alive func(context.Context, string) (bool, error)) (int, error) {
	entries, err := os.ReadDir(directory)
	if errors.Is(err, fs.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	removed := 0
	var failed error
	for _, entry := range entries {
		if ctx.Err() != nil {
			return removed, ctx.Err()
		}
		if managed[entry.Name()] || !entry.IsDir() || !instanceName.MatchString(entry.Name()) {
			continue
		}
		info, err := entry.Info()
		if err != nil || time.Since(info.ModTime()) < InstanceGrace {
			continue
		}
		ok, err := removeInstance(ctx, directory, entry.Name(), alive)
		if ok {
			removed++
		}
		failed = errors.Join(failed, err)
	}
	return removed, failed
}

// removeInstance deletes one instance directory if its supervisor is gone.
func removeInstance(ctx context.Context, directory, name string, alive func(context.Context, string) (bool, error)) (bool, error) {
	if !filepath.IsAbs(directory) || !instanceName.MatchString(name) {
		return false, fmt.Errorf("not an instance directory: %q", name)
	}
	info, err := os.Lstat(filepath.Join(directory, name))
	if errors.Is(err, fs.ErrNotExist) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	if !info.IsDir() {
		return false, fmt.Errorf("not an instance directory: %q", name)
	}
	if gone, err := instanceGone(ctx, directory, name, alive); err != nil || !gone {
		return false, err
	}
	// The root handle keeps the deletion inside directory.
	root, err := os.OpenRoot(directory)
	if err != nil {
		return false, err
	}
	defer root.Close()
	err = root.RemoveAll(name)
	return err == nil, err
}

// InstanceGone reports a supervisor confirmed stopped. One launched recently
// may not be visible yet, so it never counts as gone.
func InstanceGone(ctx context.Context, directory, name string) (bool, error) {
	info, err := os.Lstat(filepath.Join(directory, name))
	if err != nil || time.Since(info.ModTime()) < InstanceGrace {
		return false, err
	}
	return instanceGone(ctx, directory, name, tmux.HasManagedSession)
}

// instanceGone needs both proofs: tmux finds no session, and nothing accepts
// connections on the socket. A dashboard started with another tmux socket
// directory sees no session for a supervisor that is still serving.
func instanceGone(ctx context.Context, directory, name string, alive func(context.Context, string) (bool, error)) (bool, error) {
	conn, err := (&net.Dialer{}).DialContext(ctx, "unix", filepath.Join(directory, name, "s"))
	if err == nil {
		return false, conn.Close()
	}
	if !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, syscall.ECONNREFUSED) {
		return false, err
	}
	running, err := alive(ctx, name)
	return err == nil && !running, err
}
