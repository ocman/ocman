package pluginsmod

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"time"

	plugins "github.com/ocman/ocman/sdk/protocol"
)

// microphoneStatus lists which other plugins on this machine claim to use a
// microphone. It reads live claims without calling any plugin, and checks the
// current grants of both the reader and every claimant.
func (m *Module) microphoneStatus(ctx context.Context, reader string, call plugins.Call) (plugins.MicrophoneStatus, error) {
	status := plugins.MicrophoneStatus{Uses: []plugins.MicrophoneUse{}}
	if plugins.ValidateMicrophoneStatusCall(call) != nil {
		return status, &plugins.WireError{Category: plugins.ErrorInvalidArgument}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.store == nil {
		return status, plugins.ErrUnavailable
	}
	if err := m.store.WithPluginAuthorization(ctx, reader, func(d plugins.Description, grants []string) error {
		if !d.MicrophoneReadAllowed(grants) {
			return &plugins.WireError{Category: plugins.ErrorPermissionDenied}
		}
		return nil
	}); err != nil {
		return status, err
	}
	for id, process := range m.processes {
		via, ok := process.MicrophoneUse(time.Now())
		if !ok || id == reader {
			continue
		}
		err := m.store.WithPluginAuthorization(ctx, id, func(d plugins.Description, grants []string) error {
			if d.MicrophoneClaimAllowed(grants) {
				status.Uses = append(status.Uses, plugins.MicrophoneUse{PluginID: id, Via: via})
			}
			return nil
		})
		if err != nil && !errors.Is(err, plugins.ErrUnavailable) {
			return status, err
		}
	}
	slices.SortFunc(status.Uses, func(a, b plugins.MicrophoneUse) int { return cmp.Compare(a.PluginID, b.PluginID) })
	return status, nil
}
