package server

import (
	"testing"

	"github.com/ocman/ocman/internal/hostsvc"
	"github.com/ocman/ocman/internal/remote"
)

type machineTestHost struct{ hostsvc.Host }

func TestMachineTargetsListsLocalThenEnabledRemotes(t *testing.T) {
	srv := testServer(t)
	local := machineTestHost{}
	srv.hostRouter = hostsvc.NewRouter(local)
	fractal := machineTestHost{}
	srv.hostRouter.RegisterRemote("r-fractal", fractal)

	targets := srv.machineTargets(t.Context())
	if len(targets) != 1 || !targets[0].Local || targets[0].RemoteID != "local" || targets[0].Host != local || targets[0].Name == "" {
		t.Fatalf("single-host targets = %+v", targets)
	}

	got := srv.remoteMachineTargets([]remote.RemoteStatus{
		{LocalID: 1, RemoteID: "r-fractal", Hostname: "fractal", Enabled: true, LastSeen: 5},
		{LocalID: 2, RemoteID: "r-pi", DisplayName: "pi-lab", Enabled: true, LastSeen: 7},
		{LocalID: 3, Address: "buildbox:8230", Enabled: true},
		{LocalID: 4, RemoteID: "r-off", Hostname: "disabled", Enabled: false},
	})
	if len(got) != 3 {
		t.Fatalf("targets = %+v", got)
	}
	if got[0].Name != "fractal" || got[0].Host != fractal || got[0].LastSeen != 5 {
		t.Errorf("connected remote = %+v", got[0])
	}
	if got[1].Name != "pi-lab" || got[1].Host != nil || got[1].RemoteID != "r-pi" {
		t.Errorf("offline remote = %+v", got[1])
	}
	if got[2].Name != "buildbox:8230" || got[2].RemoteID != "remote-3" || got[2].Host != nil {
		t.Errorf("never-connected remote = %+v", got[2])
	}
}
