package server

import (
	"cmp"
	"context"
	"strconv"
	"strings"

	"github.com/ocman/ocman/internal/hostsvc"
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
// is healthy and its own Host is published. A row whose instance ID belongs to
// another connected row carries no ID, since using it would reach that machine.
func remoteProjectMachines(statuses []remote.RemoteStatus, published func(int64) (hostsvc.Host, string, bool), loaded func(string) bool) []projectsmod.Machine {
	machines := make([]projectsmod.Machine, 0, len(statuses))
	owned, own := map[string]bool{}, make([]bool, len(statuses))
	for i, st := range statuses {
		machine := projectsmod.Machine{Name: agentMachineName(st.DisplayName, st.Hostname, st.Address, st.LocalID), RemoteID: st.RemoteID, Status: st.Health}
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
		// A refused duplicate stays unaddressable after the owner is gone.
		if statuses[i].Health == string(remote.HealthDuplicateID) || !own[i] && owned[machines[i].RemoteID] {
			machines[i].RemoteID = ""
		}
	}
	return machines
}

// agentMachineName names a remote for agents, never by its address.
func agentMachineName(display, hostname, address string, localID int64) string {
	if display != "" && withoutScheme(display) != withoutScheme(address) {
		return display
	}
	return cmp.Or(hostname, "Remote "+strconv.FormatInt(localID, 10))
}

func withoutScheme(address string) string {
	if _, rest, ok := strings.Cut(address, "://"); ok {
		return rest
	}
	return address
}

// machinePlatforms lists the platform IDs a machine serves, exactly as the
// registry routes them. Removed or disabled local connections are left out:
// they stay registered only to read history. Platform.Available also counts
// retained history, so a local account must be ready on its Host as well,
// matching what remote owners report about theirs.
func (s *Server) machinePlatforms(ctx context.Context, remoteID string) ([]projectsmod.MachinePlatform, error) {
	if s.registry == nil {
		return nil, nil
	}
	var accounts map[string]hostsvc.ConnectionView
	if remoteID == state.LocalRemoteID {
		var err error
		if accounts, err = s.localAccounts(ctx); err != nil {
			return nil, err
		}
	}
	var out []projectsmod.MachinePlatform
	for _, entry := range s.registry.Entries() {
		owner, _ := platforms.SplitPlatformID(string(entry.Key))
		if state.NormalizeRemoteID(owner) != remoteID {
			continue
		}
		p := entry.Platform
		row := projectsmod.MachinePlatform{ID: string(entry.Key), Name: p.DisplayName(), Kind: string(p.ID().Base()), Available: p.Available(ctx)}
		if native, ok := p.(interface{ NativeKind() platforms.ID }); ok {
			row.Kind = string(native.NativeKind())
		}
		if accounts != nil {
			account, ok := accounts[row.ID]
			if !ok || !account.Enabled {
				continue
			}
			row.Name, row.Kind = account.Name, account.Kind
			row.Available = row.Available && account.Status == "ready"
		}
		if runtime, ok := p.(hostsvc.RuntimeAvailability); ok {
			row.Available = row.Available && runtime.RuntimeAvailable()
		}
		if account, ok := p.(interface{ Selectable() bool }); ok {
			row.Available = row.Available && account.Selectable()
		}
		out = append(out, row)
	}
	return out, nil
}

// localAccounts returns this machine's named accounts by routing ID, or nil
// when it has none and platforms go by their plain names.
func (s *Server) localAccounts(ctx context.Context) (map[string]hostsvc.ConnectionView, error) {
	host, ok := s.router().Local().(hostsvc.ConnectionHost)
	if !ok {
		return nil, nil
	}
	inventory, err := host.InventoryPlatformConnections(ctx)
	if err != nil || !inventory.Supported {
		return nil, err
	}
	accounts := make(map[string]hostsvc.ConnectionView, len(inventory.Connections))
	for _, c := range inventory.Connections {
		accounts[c.ID] = c
	}
	return accounts, nil
}
