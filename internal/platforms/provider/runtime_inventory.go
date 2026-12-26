package provider

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/ocruntime"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/state"
)

type ManagedProviderStore interface {
	ListManagedProviders(context.Context, string) ([]string, error)
	GetManagedProvider(context.Context, string, string) (state.ManagedInstance, bool, error)
}

type InstanceLivenessProbe interface {
	Alive(context.Context, *ocruntime.Instance) (bool, error)
}

// PersistedRuntimeSessions reads every recorded supervisor without attaching,
// launching, draining or adopting it. An unreadable endpoint is absent only
// when the owner confirms its tracked process has stopped.
func PersistedRuntimeSessions(ctx context.Context, platform string, store ManagedProviderStore, runtime InstanceLivenessProbe) ([]db.Session, error) {
	if store == nil {
		return nil, nil
	}
	if runtime == nil {
		return nil, fmt.Errorf("supervisor liveness probe unavailable")
	}
	roots, err := store.ListManagedProviders(ctx, platform)
	if err != nil {
		return nil, err
	}
	var rows []db.Session
	for _, root := range roots {
		row, exists, err := store.GetManagedProvider(ctx, platform, root)
		if err != nil {
			return nil, err
		}
		if !exists {
			continue
		}
		adapter, probeErr := New(ctx, strings.TrimPrefix(row.Endpoint, "unix://"))
		var sessions []db.Session
		if probeErr == nil {
			if string(adapter.ID()) != platform {
				adapter.Close()
				return nil, fmt.Errorf("persisted supervisor platform changed")
			}
			sessions, probeErr = adapter.RuntimeSessions(ctx)
			adapter.Close()
		}
		if probeErr != nil {
			inst := &ocruntime.Instance{Endpoint: row.Endpoint, Kind: row.Kind, ID: row.RuntimeID, PID: row.PID, RepoRoot: root}
			if alive, err := runtime.Alive(ctx, inst); err != nil || alive {
				return nil, fmt.Errorf("cannot verify persisted %s supervisor for %s: %w", platform, root, probeErr)
			}
			continue
		}
		rows = append(rows, sessions...)
	}
	return rows, ctx.Err()
}

// SupervisorSessions reads the attached supervisor and every recorded one. It
// fails while a supervisor is being replaced, because its sessions can move.
func SupervisorSessions(ctx context.Context, platform string, slot *SupervisorSlot, store ManagedProviderStore, runtime InstanceLivenessProbe) ([]db.Session, error) {
	settled := func() (*Adapter, error) {
		adapter, _, draining, closed := slot.State()
		if closed || draining {
			return nil, fmt.Errorf("%s supervisor is closed or draining", platform)
		}
		return adapter, nil
	}
	adapter, err := settled()
	if err != nil {
		return nil, err
	}
	var rows []db.Session
	if adapter != nil {
		if rows, err = adapter.RuntimeSessions(ctx); err != nil {
			return nil, err
		}
	}
	persisted, err := PersistedRuntimeSessions(ctx, platform, store, runtime)
	if err != nil {
		return nil, err
	}
	if _, err := settled(); err != nil {
		return nil, err
	}
	return append(rows, persisted...), nil
}

// SupervisorReloadIdle verifies that a temporary supervisor reader has no
// active turns and no pending permissions or questions.
func SupervisorReloadIdle(ctx context.Context, a *Adapter, expectedPlatform platforms.ID) (bool, error) {
	if a.ID() != expectedPlatform || !a.Capabilities().RespondPermission || !a.Capabilities().RespondQuestion {
		return false, fmt.Errorf("%s supervisor cannot verify pending prompts", expectedPlatform)
	}
	rows, err := a.RuntimeSessions(ctx)
	if err != nil {
		return false, err
	}
	for _, row := range rows {
		if platforms.ReloadSessionActive(row) {
			return false, nil
		}
		perms, err := a.RefreshPermissions(ctx, row.ID)
		if err != nil {
			return false, err
		}
		qs, err := a.RefreshQuestions(ctx, row.ID)
		if err != nil {
			return false, err
		}
		if len(perms) != 0 || len(qs) != 0 {
			return false, nil
		}
	}
	return true, ctx.Err()
}

func EndpointReloadIdle(ctx context.Context, endpoint string, expectedPlatform platforms.ID) (bool, error) {
	a, err := New(ctx, strings.TrimPrefix(endpoint, "unix://"))
	if err != nil {
		return false, err
	}
	defer a.Close()
	return SupervisorReloadIdle(ctx, a, expectedPlatform)
}

func DialPersistedSupervisor(ctx context.Context, platform, root string, row state.ManagedInstance, runtime InstanceLivenessProbe) (*Adapter, error) {
	a, err := New(ctx, strings.TrimPrefix(row.Endpoint, "unix://"))
	if err == nil {
		return a, nil
	}
	inst := &ocruntime.Instance{Endpoint: row.Endpoint, Kind: row.Kind, ID: row.RuntimeID, PID: row.PID, RepoRoot: root}
	if alive, aliveErr := runtime.Alive(ctx, inst); aliveErr == nil && !alive {
		return nil, nil
	} else {
		return nil, fmt.Errorf("cannot inspect persisted %s supervisor for %s: %w", platform, root, errors.Join(err, aliveErr))
	}
}

func ForEachPersistedSupervisor(ctx context.Context, platform string, store ManagedProviderStore, runtime InstanceLivenessProbe, skip func(string) bool, visit func(string, *Adapter) (bool, error)) (bool, error) {
	if store == nil || runtime == nil {
		return true, nil
	}
	roots, err := store.ListManagedProviders(ctx, platform)
	if err != nil {
		return false, err
	}
	allOK := true
	for _, root := range roots {
		if skip != nil && skip(root) {
			continue
		}
		row, exists, err := store.GetManagedProvider(ctx, platform, root)
		if err != nil || !exists {
			if err != nil {
				return false, err
			}
			continue
		}
		a, err := DialPersistedSupervisor(ctx, platform, root, row, runtime)
		if err != nil || a == nil {
			if err != nil {
				return false, err
			}
			continue
		}
		ok, err := visit(root, a)
		a.Close()
		if err != nil {
			return false, err
		}
		if !ok {
			allOK = false
		}
	}
	return allOK, ctx.Err()
}

// EnsurePrivateRuntimeDir creates and verifies a chain of 0700 non-symlink
// subdirectories below ownerDir, returning the resolved full path.
func EnsurePrivateRuntimeDir(ownerDir, label string, parts ...string) (string, error) {
	base, err := filepath.EvalSymlinks(ownerDir)
	if err != nil {
		return "", err
	}
	root, err := os.OpenRoot(base)
	if err != nil {
		return "", err
	}
	defer func() { _ = root.Close() }()
	for _, part := range parts {
		if err := root.Mkdir(part, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
			return "", err
		}
		info, err := root.Lstat(part)
		if err != nil {
			return "", err
		}
		if !info.IsDir() || info.Mode().Perm() != 0o700 {
			return "", fmt.Errorf("%s runtime directory must be private and not a symlink", label)
		}
		next, err := root.OpenRoot(part)
		if err != nil {
			return "", err
		}
		if opened, err := next.Stat("."); err != nil || !os.SameFile(info, opened) {
			_ = next.Close()
			return "", fmt.Errorf("%s runtime directory changed during preparation", label)
		}
		_ = root.Close()
		root = next
	}
	return filepath.Join(append([]string{base}, parts...)...), nil
}

func MergeWorktreeRuntimeSessions(base, live []db.Session, platformName string) ([]db.Session, error) {
	seen := make(map[string]string, len(base))
	for _, row := range base {
		seen[row.ID] = row.Directory
	}
	for _, row := range live {
		if row.ID == "" || row.Directory == "" {
			return nil, platforms.ErrHistoryUnavailable
		}
		if dir, ok := seen[row.ID]; ok {
			if dir != row.Directory {
				return nil, fmt.Errorf("%s runtime directory disagrees with its source", platformName)
			}
			continue
		}
		base = append(base, row)
		seen[row.ID] = row.Directory
	}
	return base, nil
}

func MergeWorktreeRuntimeLifecycle(out db.SessionLifecycle, id string, runtime []db.Session, platformName string, overwriteNonActive bool) (db.SessionLifecycle, error) {
	active := !overwriteNonActive
	for _, row := range runtime {
		if row.ID != id {
			continue
		}
		if row.Directory != out.Directory {
			return db.SessionLifecycle{}, fmt.Errorf("%s runtime directory disagrees with its source", platformName)
		}
		if !active || row.Status == db.StatusBusy || row.Status == db.StatusWaiting {
			out.Status = row.Status
		}
		if row.PendingPermission || row.PendingQuestion {
			out.Status = db.StatusWaiting
		}
		if row.BackgroundTaskCount != 0 || row.BackgroundServiceCount != 0 {
			out.Status = db.StatusBusy
		}
		if overwriteNonActive {
			active = out.Status == db.StatusBusy || out.Status == db.StatusWaiting
		}
		out.LatestMessageCreated = max(out.LatestMessageCreated, row.TimeUpdated)
	}
	return out, nil
}
