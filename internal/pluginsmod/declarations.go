package pluginsmod

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/ocman/ocman/internal/remote"
	"github.com/ocman/ocman/internal/state"
	plugins "github.com/ocman/ocman/sdk/protocol"
	log "github.com/sirupsen/logrus"
)

func (m *Module) pluginDeclarations(ctx context.Context, owner string) ([]state.PluginRegistration, error) {
	// There is no per-plugin I/O on the declaration path. Bound the shared
	// database read or owner RPC instead, including calls to older owners.
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if owner == "local" {
		return m.readPluginDeclarations(ctx)
	}
	// Older owners ignore Read and return the full catalog, which is still
	// compatible with this projection. No new RPC operation is needed.
	response := m.RouteOperation(ctx, owner, remote.PluginRequest{Operation: "catalog", Read: true})
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if response.Error != nil {
		return nil, response.Error
	}
	var registrations []state.PluginRegistration
	if err := json.Unmarshal(response.Value, &registrations); err != nil {
		return nil, err
	}
	return registrations, nil
}

func (m *Module) readPluginDeclarations(ctx context.Context) ([]state.PluginRegistration, error) {
	if m.store == nil {
		return nil, plugins.ErrUnavailable
	}
	registrations, err := m.store.ListPluginDeclarations(ctx)
	if err != nil && !errors.Is(err, context.Canceled) {
		log.WithError(err).Warn("listing local plugin declarations")
	}
	return registrations, err
}
