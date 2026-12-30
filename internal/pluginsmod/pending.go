package pluginsmod

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"

	"github.com/ocman/ocman/internal/state"
	plugins "github.com/ocman/ocman/sdk/protocol"
)

// pendingPlugin is a new executable a rescan found for a running plugin. The
// plugin keeps its registration and process until the user installs it.
type pendingPlugin struct {
	// Approval ties an installation to exactly what was reviewed.
	Approval    string              `json:"approval"`
	Checksum    string              `json:"checksum"`
	Description plugins.Description `json:"description"`
	path        string
}

// listedPlugin is a registration as the catalog shows it.
type listedPlugin struct {
	state.PluginRegistration
	Pending *pendingPlugin `json:"pending,omitempty"`
}

func newPendingPlugin(candidate plugins.Discovery) pendingPlugin {
	reviewed, _ := json.Marshal([]any{candidate.Description, candidate.Path, candidate.Checksum})
	fingerprint := sha256.Sum256(reviewed)
	return pendingPlugin{Approval: hex.EncodeToString(fingerprint[:]), Checksum: candidate.Checksum, Description: candidate.Description, path: candidate.Path}
}

func (p pendingPlugin) discovery() plugins.Discovery {
	return plugins.Discovery{Path: p.path, Checksum: p.Checksum, Description: p.Description}
}

// supervisedLocked reports whether p has a process a rescan must not stop.
func (m *Module) supervisedLocked(p state.PluginRegistration) bool {
	return p.Enabled && !p.Removed && m.processes[p.Description.ID] != nil
}

// executableReplacedLocked reports whether p runs an executable that is no
// longer on disk, so that restarting it could only stop it. It asks the file,
// because a scan may not have seen or understood the replacement.
func (m *Module) executableReplacedLocked(p state.PluginRegistration) bool {
	if !m.supervisedLocked(p) {
		return false
	}
	_, waiting := m.pending[p.Description.ID]
	return waiting || verifyInstalled(p) != nil
}

func sameExecutable(p state.PluginRegistration, candidate plugins.Discovery) bool {
	if p.ExecutablePath != candidate.Path || p.Checksum != candidate.Checksum {
		return false
	}
	registered, _ := json.Marshal(p.Description)
	found, _ := json.Marshal(candidate.Description)
	return bytes.Equal(registered, found)
}

// keepUndescribedLocked reports whether p outlives a scan that could not
// describe its executable. Describing the approved file can fail on a loaded
// machine, and a broken replacement is no reason to stop the running version.
func (m *Module) keepUndescribedLocked(p state.PluginRegistration, catalog []plugins.Discovery) bool {
	for _, candidate := range catalog {
		if candidate.Path != p.ExecutablePath || candidate.Err == nil {
			continue
		}
		// Another identity at this path means the plugin itself is gone.
		if id := candidate.Description.ID; id != "" && id != p.Description.ID {
			return false
		}
		return candidate.Checksum == p.Checksum || m.supervisedLocked(p)
	}
	return false
}

// keepPending keeps a version an earlier scan found when this one could
// not describe the same file again.
func keepPending(found pendingPlugin, catalog []plugins.Discovery) bool {
	return slices.ContainsFunc(catalog, func(candidate plugins.Discovery) bool {
		return candidate.Err != nil && candidate.Path == found.path && candidate.Checksum == found.Checksum
	})
}

func (m *Module) listPluginsLocked(ctx context.Context) ([]listedPlugin, error) {
	registrations, err := m.store.ListPlugins(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]listedPlugin, len(registrations))
	for i, p := range registrations {
		out[i].PluginRegistration = p
		if pending, ok := m.pending[p.Description.ID]; ok {
			out[i].Pending = &pending
		}
	}
	return out, nil
}

// installPendingLocked replaces p with the executable the user reviewed. As
// for a repository update, grants carry over unless it asks for more. The
// previous executable is already gone, so a version that does not start stays
// registered and unhealthy.
func (m *Module) installPendingLocked(ctx context.Context, p state.PluginRegistration, approval string) error {
	pending, ok := m.pending[p.Description.ID]
	if !ok || approval != pending.Approval {
		return errPluginConflict
	}
	if err := verifyInstalled(state.PluginRegistration{ExecutablePath: pending.path, Checksum: pending.Checksum}); err != nil {
		return errors.Join(errPluginConflict, err)
	}
	_, err := m.registerInstalledLocked(ctx, &p, pending.discovery())
	return err
}

// adoptPendingLocked registers a found executable for a plugin that was just
// disabled, so enabling it reviews the version that is actually on disk.
func (m *Module) adoptPendingLocked(ctx context.Context, id string) error {
	pending, ok := m.pending[id]
	if !ok {
		return nil
	}
	if err := m.store.DiscoverPlugin(ctx, pending.Description, pending.path, pending.Checksum, nil); err != nil {
		return err
	}
	delete(m.pending, id)
	return nil
}
