package local

import (
	"context"

	"github.com/ocman/ocman/internal/ocruntime"
)

// ProviderInventory names every supervisor this machine tracks, across the
// machine-wide integrations and all named connections.
type ProviderInventory interface {
	ManagedRuntimeIDs(context.Context) (map[string]bool, error)
}

// SweepProviderRuntimes removes the runtime directories that crashed
// supervisors and earlier versions left on this machine, and returns how many.
// ProviderManager discards one itself after a normal stop. An unreadable
// inventory deletes nothing.
func SweepProviderRuntimes(ctx context.Context, inventory ProviderInventory, directory string) (int, error) {
	managed, err := inventory.ManagedRuntimeIDs(ctx)
	if err != nil {
		return 0, err
	}
	return ocruntime.SweepInstances(ctx, directory, managed)
}
