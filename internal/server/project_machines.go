package server

import (
	"context"
	"strconv"

	"github.com/ocman/ocman/internal/hostsvc"
	"github.com/ocman/ocman/internal/platformconnections"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/projectsmod"
	"github.com/ocman/ocman/internal/remote"
	"github.com/ocman/ocman/internal/state"
)

// projectMachines lists this machine, then every configured remote, for the
// projects MCP tool.
func (s *Server) projectMachines(ctx context.Context) ([]projectsmod.Machine, error) {
	local := projectsmod.Machine{Name: localMachineName(), RemoteID: state.LocalRemoteID, Connected: true, Status: projectsmod.MachineConnected, ProjectsLoaded: true}
	if local.Name == "" {
		local.Name = "This machine"
	}
	machines := []projectsmod.Machine{local}
	if s.remotes == nil {
		return machines, nil
	}
	statuses, err := s.remotes.List(ctx)
	if err != nil {
		return nil, err
	}
	return append(machines, remoteProjectMachines(statuses, s.remotes.PublishedHost, s.remotes.InventoryLoaded)...), nil
}

// remoteProjectMachines reports a row as connected only while its connection
// is healthy and its own Host is published. Names never fall back to the address, and a row whose instance ID
// belongs to another connected row carries no ID, since using it would reach
// that other machine.
func remoteProjectMachines(statuses []remote.RemoteStatus, published func(int64) (hostsvc.Host, string, bool), loaded func(string) bool) []projectsmod.Machine {
	machines := make([]projectsmod.Machine, 0, len(statuses))
	owned, own := map[string]bool{}, make([]bool, len(statuses))
	for i, st := range statuses {
		machine := projectsmod.Machine{Name: st.DisplayName, RemoteID: st.RemoteID, Status: st.Health}
		if machine.Name == "" || machine.Name == st.Address {
			machine.Name = st.Hostname
		}
		if machine.Name == "" {
			machine.Name = "Remote " + strconv.FormatInt(st.LocalID, 10)
		}
		_, id, ok := published(st.LocalID)
		ok = ok && id != "" && id == st.RemoteID
		if ok {
			owned[id], own[i] = true, true
		}
		healthy := st.Health == string(remote.HealthConnected)
		switch {
		case !st.Enabled:
			machine.Status = projectsmod.MachineDisabled
		case ok && healthy:
			machine.Connected, machine.Status = true, projectsmod.MachineConnected
			machine.ProjectsLoaded = loaded(id)
		case st.Health == "" || healthy:
			// The saved health outlives the connection it described.
			machine.Status = projectsmod.MachineOffline
		}
		machines = append(machines, machine)
	}
	for i := range machines {
		if !own[i] && owned[machines[i].RemoteID] {
			machines[i].RemoteID = ""
		}
	}
	return machines
}

// machinePlatforms lists the platform IDs a machine serves, exactly as the
// registry routes them. Removed or disabled local connections are left out:
// they stay registered only to read history.
func (s *Server) machinePlatforms(ctx context.Context, remoteID string) ([]projectsmod.MachinePlatform, error) {
	if s.registry == nil {
		return nil, nil
	}
	var named map[string]platformconnections.Connection
	if s.connectionStore != nil && remoteID == state.LocalRemoteID {
		collection, err := s.connectionStore.Read(ctx)
		if err != nil {
			return nil, err
		}
		named = make(map[string]platformconnections.Connection, len(collection.Connections))
		for _, c := range collection.Connections {
			named[c.ID] = c
		}
	}
	var out []projectsmod.MachinePlatform
	for _, entry := range s.registry.Entries() {
		owner, _ := platforms.SplitPlatformID(string(entry.Key))
		if state.NormalizeRemoteID(owner) != remoteID {
			continue
		}
		p := entry.Platform
		row := projectsmod.MachinePlatform{ID: string(entry.Key), Name: p.DisplayName(), Kind: string(p.ID().Base())}
		if native, ok := p.(interface{ NativeKind() platforms.ID }); ok {
			row.Kind = string(native.NativeKind())
		}
		if named != nil {
			c, ok := named[row.ID]
			if !ok || !c.Enabled || c.Removed {
				continue
			}
			row.Name, row.Kind = c.Name, c.Kind
		}
		row.Available = p.Available(ctx)
		if account, ok := p.(interface{ Selectable() bool }); ok {
			row.Available = row.Available && account.Selectable()
		}
		out = append(out, row)
	}
	return out, nil
}
