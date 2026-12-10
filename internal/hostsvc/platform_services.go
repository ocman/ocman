package hostsvc

import (
	"context"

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
// does not list.
type RuntimeRestarter interface {
	RestartRuntime(ctx context.Context, dir string) (*EnsureRuntimeResult, error)
}

type PlatformHooks interface {
	Hook(context.Context, providerprotocol.HookEvent) error
	HookPluginManager
}

type PlatformServiceProvider interface {
	HostServices() PlatformServices
}
