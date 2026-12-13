package server

import (
	"testing"

	"github.com/ocman/ocman/internal/hostsvc"
	"github.com/ocman/ocman/internal/remote"
)

type machineTestHost struct {
	hostsvc.Host
	name string
}

func TestMachineTargetsListsLocalFirst(t *testing.T) {
	srv := testServer(t)
	local := machineTestHost{name: "local"}
	srv.hostRouter = hostsvc.NewRouter(local)
	targets := srv.machineTargets(t.Context())
	if len(targets) != 1 || !targets[0].Local || targets[0].Key != "local" || targets[0].Host != local || targets[0].Name == "" {
		t.Fatalf("single-host targets = %+v", targets)
	}
}

func TestRemoteMachineTargetsBindHostsToTheirConfigurationRow(t *testing.T) {
	fractal := machineTestHost{name: "fractal"}
	replacement := machineTestHost{name: "replacement"}
	published := func(localID int64) (hostsvc.Host, string, bool) {
		switch localID {
		case 1:
			return fractal, "shared", true
		case 6:
			// Reconnected to another instance after the status list was read.
			return replacement, "r-new", true
		}
		return nil, "", false
	}
	got := remoteMachineTargets([]remote.RemoteStatus{
		{LocalID: 1, RemoteID: "shared", Hostname: "fractal", Enabled: true, LastSeen: 5},
		// A refused duplicate shares the accepted owner's instance ID but
		// must not borrow its Host or row key.
		{LocalID: 2, RemoteID: "shared", Hostname: "clone", Enabled: true, Health: "duplicate-identity"},
		{LocalID: 3, RemoteID: "r-pi", DisplayName: "pi-lab", Enabled: true, LastSeen: 7},
		{LocalID: 4, Address: "buildbox:8230", Enabled: true},
		{LocalID: 5, RemoteID: "r-off", Hostname: "disabled", Enabled: false},
		{LocalID: 6, RemoteID: "r-old", Hostname: "swapped", Enabled: true},
	}, published)
	if len(got) != 5 {
		t.Fatalf("targets = %+v", got)
	}
	if got[0].Key != "remote-1" || got[0].Name != "fractal" || got[0].Host != fractal || got[0].LastSeen != 5 {
		t.Errorf("connected remote = %+v", got[0])
	}
	if got[1].Key != "remote-2" || got[1].Name != "clone" || got[1].Host != nil {
		t.Errorf("duplicate remote = %+v", got[1])
	}
	if got[2].Name != "pi-lab" || got[2].Host != nil || got[2].RemoteID != "r-pi" {
		t.Errorf("offline remote = %+v", got[2])
	}
	if got[3].Name != "buildbox:8230" || got[3].Key != "remote-4" || got[3].Host != nil {
		t.Errorf("never-connected remote = %+v", got[3])
	}
	if got[4].RemoteID != "r-old" || got[4].Host != nil {
		t.Errorf("stats from a replacement instance attached to the old row = %+v", got[4])
	}
}
