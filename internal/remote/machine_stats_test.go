package remote

import (
	"context"
	"errors"
	"testing"

	"github.com/ocman/ocman/internal/hostsvc"
	"github.com/ocman/ocman/internal/platforms"
	pb "github.com/ocman/ocman/internal/remote/proto"
)

type machineOwnerHost struct {
	localStubHost
	stats hostsvc.MachineStats
	err   error
}

func (h machineOwnerHost) MachineStats(context.Context) (hostsvc.MachineStats, error) {
	return h.stats, h.err
}

func TestMachineStatsOwnerRoundTrip(t *testing.T) {
	owner := machineOwnerHost{stats: hostsvc.MachineStats{
		Timestamp: 42, Hostname: "fractal", OS: "arch", CPUPercent: 34, Cores: 16, Load: []float64{1, 2, 3},
		MemoryUsed: 13 << 30, MemoryTotal: 32 << 30, Managed: &hostsvc.ManagedUsage{CPUPercent: 9, MemoryBytes: 2 << 30, Processes: 6},
	}}
	server := NewServer(platforms.NewRegistry(), owner, "remote", "test")
	host := newRemoteHost(&RemoteConn{client: pb.NewOcmanClient(startTestServer(t, "token", server))})
	got, err := host.MachineStats(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if got.Hostname != "fractal" || got.MemoryTotal != 32<<30 || len(got.Load) != 3 || got.Managed == nil || got.Managed.Processes != 6 {
		t.Fatalf("lost owner sample: %+v", got)
	}

	owner.err = errors.New("probe failed")
	failing := NewServer(platforms.NewRegistry(), owner, "remote", "test")
	host = newRemoteHost(&RemoteConn{client: pb.NewOcmanClient(startTestServer(t, "token", failing))})
	if _, err := host.MachineStats(t.Context()); err == nil {
		t.Fatal("ignored owner failure")
	}

	if _, err := newRemoteHost(&RemoteConn{}).MachineStats(t.Context()); !errors.Is(err, platforms.ErrRemoteOffline) {
		t.Fatalf("offline owner did not fail closed: %v", err)
	}
}

func TestMachineStatsUnsupportedOwner(t *testing.T) {
	server := NewServer(platforms.NewRegistry(), localStubHost{}, "remote", "test")
	host := newRemoteHost(&RemoteConn{client: pb.NewOcmanClient(startTestServer(t, "token", server))})
	if _, err := host.MachineStats(t.Context()); !errors.Is(err, platforms.ErrUnsupported) {
		t.Fatalf("owner without machine stats not classified as unsupported: %v", err)
	}
}
