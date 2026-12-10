package hostsvc

import (
	"context"
	"errors"

	"github.com/ocman/ocman/internal/providerprotocol"
)

// PlatformServices retains optional host capabilities across identity adapters.
// None of these interfaces resolves or executes an application session ID.
type PlatformServices struct {
	Runtime RuntimeEnsurer
	Namer   WorktreeNamer
	Hooks   PlatformHooks
	Idle    IdleProjectRuntime
	Restart RuntimeRestarter
}

// RuntimeRestarter restarts a platform's own managed runtime, such as a
// platform connection's OpenCode server, which the host's managed inventory
// does not list. Without interrupt it returns ErrRuntimeBusy, keeping the
// runtime, unless the runtime itself reports no running turns.
type RuntimeRestarter interface {
	RestartRuntime(ctx context.Context, dir string, interrupt bool) (*EnsureRuntimeResult, error)
}

// ErrRuntimeBusy refuses a restart that could interrupt running turns.
var ErrRuntimeBusy = errors.New("runtime is running turns or its activity is unknown")

type PlatformHooks interface {
	Hook(context.Context, providerprotocol.HookEvent) error
	HookPluginManager
}

type PlatformServiceProvider interface {
	HostServices() PlatformServices
}
