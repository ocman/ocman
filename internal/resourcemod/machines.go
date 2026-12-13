package resourcemod

import (
	"context"
	"net/http"
	"sync"
	"time"

	"github.com/ocman/ocman/internal/hostsvc"
	"github.com/ocman/ocman/internal/httpx"
)

// MachineTarget is one machine the hub knows about. Host is nil while a
// remote is disconnected.
type MachineTarget struct {
	RemoteID string
	Name     string
	Local    bool
	LastSeen int64
	Host     hostsvc.Host
}

// Machine is one row of GET /api/machines. Stats is absent when the machine
// is offline or cannot report usage; Error names the reason without detail.
type Machine struct {
	RemoteID string                `json:"remoteId"`
	Name     string                `json:"name"`
	Local    bool                  `json:"local,omitempty"`
	Online   bool                  `json:"online"`
	LastSeen int64                 `json:"lastSeen,omitempty"`
	Stats    *hostsvc.MachineStats `json:"stats,omitempty"`
	Error    string                `json:"error,omitempty"`
}

const machineStatsTimeout = 4 * time.Second

func (m *Module) machines(w http.ResponseWriter, r *http.Request) {
	var targets []MachineTarget
	if m.Machines != nil {
		targets = m.Machines(r.Context())
	}
	out := make([]Machine, len(targets))
	var wg sync.WaitGroup
	for i, target := range targets {
		out[i] = Machine{RemoteID: target.RemoteID, Name: target.Name, Local: target.Local, LastSeen: target.LastSeen, Online: target.Host != nil}
		if target.Host == nil {
			continue
		}
		wg.Add(1)
		go func(row *Machine, host hostsvc.Host) {
			defer wg.Done()
			row.Stats, row.Error = machineStats(r.Context(), host)
			if row.Stats != nil && row.Stats.Hostname != "" {
				row.Name = row.Stats.Hostname
			}
		}(&out[i], target.Host)
	}
	wg.Wait()
	httpx.WriteJSON(w, out)
}

func machineStats(ctx context.Context, host hostsvc.Host) (*hostsvc.MachineStats, string) {
	viewer, ok := host.(hostsvc.MachineStatsViewer)
	if !ok {
		return nil, "unsupported"
	}
	ctx, cancel := context.WithTimeout(ctx, machineStatsTimeout)
	defer cancel()
	stats, err := viewer.MachineStats(ctx)
	if err != nil {
		return nil, "unavailable"
	}
	return &stats, ""
}
