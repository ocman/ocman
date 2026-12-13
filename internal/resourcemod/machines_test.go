package resourcemod

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/ocman/ocman/internal/hostsvc"
	"github.com/ocman/ocman/internal/module/moduletest"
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

func TestMachinesRoute(t *testing.T) {
	m := &Module{Machines: func(context.Context) []MachineTarget {
		return []MachineTarget{
			{RemoteID: "local", Name: "fallback", Local: true, Host: machineHost{stats: hostsvc.MachineStats{Hostname: "dries-mbp", CPUPercent: 12, MemoryTotal: 32}}},
			{RemoteID: "r-a", Name: "a", Host: machineHost{stats: hostsvc.MachineStats{CPUPercent: 1}}},
			{RemoteID: "r-b", Name: "b", Host: machineHost{err: errors.New("secret diagnostic")}},
			{RemoteID: "r-c", Name: "c", Host: struct{ hostsvc.Host }{}},
			{RemoteID: "r-d", Name: "d", LastSeen: 99},
		}
	}}
	response := moduletest.Do(moduletest.Mount(m), "GET", "/api/machines", "", "")
	if response.Code != 200 {
		t.Fatal(response.Code, response.Body.String())
	}
	var rows []Machine
	if err := json.Unmarshal(response.Body.Bytes(), &rows); err != nil {
		t.Fatal(err)
	}
	if len(rows) != 5 {
		t.Fatalf("rows = %+v", rows)
	}
	if rows[0].Name != "dries-mbp" || !rows[0].Local || !rows[0].Online || rows[0].Stats == nil || rows[0].Stats.CPUPercent != 12 {
		t.Errorf("local row = %+v", rows[0])
	}
	if rows[1].Name != "a" || rows[1].Stats == nil {
		t.Errorf("hostname fallback row = %+v", rows[1])
	}
	if rows[2].Stats != nil || rows[2].Error != "unavailable" || !rows[2].Online {
		t.Errorf("failed row = %+v", rows[2])
	}
	if rows[3].Error != "unsupported" {
		t.Errorf("unsupported row = %+v", rows[3])
	}
	if rows[4].Online || rows[4].Stats != nil || rows[4].LastSeen != 99 {
		t.Errorf("offline row = %+v", rows[4])
	}

	empty := moduletest.Do(moduletest.Mount(&Module{}), "GET", "/api/machines", "", "")
	if empty.Code != 200 || empty.Body.String() != "[]\n" {
		t.Fatalf("no targets = %d %q", empty.Code, empty.Body.String())
	}
}
