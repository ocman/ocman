package resourcemod

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"

	"github.com/ocman/ocman/internal/hostsvc"
	"github.com/ocman/ocman/internal/module/moduletest"
	"github.com/ocman/ocman/internal/platforms"
)

type machineHost struct {
	hostsvc.Host
	stats hostsvc.MachineStats
	err   error
}

func (h machineHost) MachineStats(ctx context.Context) (hostsvc.MachineStats, error) {
	if _, ok := ctx.Deadline(); !ok {
		return hostsvc.MachineStats{}, errors.New("no deadline")
	}
	return h.stats, h.err
}

func getMachines(t *testing.T, m *Module) []Machine {
	t.Helper()
	response := moduletest.Do(moduletest.Mount(m), "GET", "/api/machines", "", "")
	if response.Code != 200 {
		t.Fatal(response.Code, response.Body.String())
	}
	var rows []Machine
	if err := json.Unmarshal(response.Body.Bytes(), &rows); err != nil {
		t.Fatal(err)
	}
	return rows
}

func TestMachinesRoute(t *testing.T) {
	m := &Module{Machines: func(context.Context) []MachineTarget {
		return []MachineTarget{
			{Key: "local", RemoteID: "local", Name: "fallback", Local: true, Host: machineHost{stats: hostsvc.MachineStats{Hostname: "dries-mbp", CPUPercent: 12, MemoryTotal: 32}}},
			{Key: "remote-1", RemoteID: "r-a", Name: "a", Host: machineHost{stats: hostsvc.MachineStats{CPUPercent: 1}}},
			{Key: "remote-2", RemoteID: "r-b", Name: "b", Host: machineHost{err: errors.New("secret diagnostic")}},
			{Key: "remote-3", RemoteID: "r-c", Name: "c", Host: struct{ hostsvc.Host }{}},
			{Key: "remote-4", RemoteID: "r-old", Name: "old", Host: machineHost{err: fmt.Errorf("remote: %w", platforms.ErrUnsupported)}},
			{Key: "remote-5", RemoteID: "r-gone", Name: "gone", Host: machineHost{err: fmt.Errorf("remote: %w", platforms.ErrRemoteOffline)}},
			{Key: "remote-6", RemoteID: "r-d", Name: "d", LastSeen: 99},
		}
	}}
	rows := getMachines(t, m)
	if len(rows) != 7 {
		t.Fatalf("rows = %+v", rows)
	}
	if rows[0].Key != "local" || rows[0].Name != "dries-mbp" || !rows[0].Local || !rows[0].Online || rows[0].Stats == nil || rows[0].Stats.CPUPercent != 12 {
		t.Errorf("local row = %+v", rows[0])
	}
	if rows[1].Name != "a" || rows[1].Stats == nil {
		t.Errorf("hostname fallback row = %+v", rows[1])
	}
	if rows[2].Stats != nil || rows[2].Error != "unavailable" || !rows[2].Online {
		t.Errorf("failed row = %+v", rows[2])
	}
	if rows[3].Error != "unsupported" || rows[4].Error != "unsupported" {
		t.Errorf("unsupported rows = %+v %+v", rows[3], rows[4])
	}
	if rows[5].Error != "unavailable" {
		t.Errorf("dropped owner row = %+v", rows[5])
	}
	if rows[6].Key != "remote-6" || rows[6].Online || rows[6].Stats != nil || rows[6].LastSeen != 99 {
		t.Errorf("offline row = %+v", rows[6])
	}
	// Only the unexpected failure is remembered for logging.
	if len(m.machineFailures.failing) != 1 || !m.machineFailures.failing["remote-2"] {
		t.Fatalf("failing = %v", m.machineFailures.failing)
	}

	empty := moduletest.Do(moduletest.Mount(&Module{}), "GET", "/api/machines", "", "")
	if empty.Code != 200 || empty.Body.String() != "[]\n" {
		t.Fatalf("no targets = %d %q", empty.Code, empty.Body.String())
	}
}

func TestMachineFailuresLogOncePerOutage(t *testing.T) {
	var f machineFailures
	target := MachineTarget{Key: "remote-1"}
	f.record(target, errors.New("boom"))
	f.record(target, errors.New("boom again"))
	if !f.failing["remote-1"] {
		t.Fatal("failure not remembered")
	}
	f.record(target, nil)
	if f.failing["remote-1"] {
		t.Fatal("recovery not recorded")
	}
	f.record(target, nil) // recovery without a failure is a no-op
}
