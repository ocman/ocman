package resourcemod

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"time"

	log "github.com/sirupsen/logrus"

	"github.com/ocman/ocman/internal/hostsvc"
	"github.com/ocman/ocman/internal/httpx"
	"github.com/ocman/ocman/internal/platforms"
)

// MachineTarget is one machine the hub knows about. Key is unique per
// configuration row; Host is nil unless that row's owner is published.
type MachineTarget struct {
	Key      string
	RemoteID string
	Name     string
	Local    bool
	LastSeen int64
	Host     hostsvc.Host
}

// Machine is one row of GET /api/machines. Stats is absent when the machine
// is offline or cannot report usage; Error names the reason without detail.
type Machine struct {
	Key      string                `json:"key"`
	RemoteID string                `json:"remoteId,omitempty"`
	Name     string                `json:"name"`
	Local    bool                  `json:"local,omitempty"`
	Online   bool                  `json:"online"`
	LastSeen int64                 `json:"lastSeen,omitempty"`
	Stats    *hostsvc.MachineStats `json:"stats,omitempty"`
	Error    string                `json:"error,omitempty"`
}

const machineStatsTimeout = 4 * time.Second

// machineFailureCooldown bounds how often one failing owner is logged while
// a sidebar keeps polling it.
const machineFailureCooldown = 10 * time.Minute

// machineFailures rate-limits failure logs per row and owner instance. A
// marker expires after the cooldown, so removed rows do not accumulate and a
// replacement instance on the same row logs its first failure at once.
type machineFailures struct {
	mu      sync.Mutex
	now     func() time.Time
	failing map[string]machineFailure
}

type machineFailure struct {
	remoteID string
	at       time.Time
}

func (f *machineFailures) record(target MachineTarget, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err == nil {
		delete(f.failing, target.Key)
		return
	}
	now := time.Now()
	if f.now != nil {
		now = f.now()
	}
	for key, mark := range f.failing {
		if now.Sub(mark.at) >= machineFailureCooldown {
			delete(f.failing, key)
		}
	}
	if mark, ok := f.failing[target.Key]; ok && mark.remoteID == target.RemoteID {
		return
	}
	if f.failing == nil {
		f.failing = map[string]machineFailure{}
	}
	f.failing[target.Key] = machineFailure{remoteID: target.RemoteID, at: now}
	log.WithError(err).WithFields(log.Fields{"machine": target.Key, "remote_id": target.RemoteID}).
		Warn("machines: read machine stats")
}

func (m *Module) machines(w http.ResponseWriter, r *http.Request) {
	var targets []MachineTarget
	if m.Machines != nil {
		targets = m.Machines(r.Context())
	}
	out := make([]Machine, len(targets))
	var wg sync.WaitGroup
	for i, target := range targets {
		out[i] = Machine{Key: target.Key, RemoteID: target.RemoteID, Name: target.Name, Local: target.Local, LastSeen: target.LastSeen, Online: target.Host != nil}
		if target.Host == nil {
			continue
		}
		wg.Add(1)
		go func(row *Machine, target MachineTarget) {
			defer wg.Done()
			row.Stats, row.Error = m.machineStats(r.Context(), target)
			if row.Stats != nil && row.Stats.Hostname != "" {
				row.Name = row.Stats.Hostname
			}
		}(&out[i], target)
	}
	wg.Wait()
	httpx.WriteJSON(w, out)
}

func (m *Module) machineStats(ctx context.Context, target MachineTarget) (*hostsvc.MachineStats, string) {
	viewer, ok := target.Host.(hostsvc.MachineStatsViewer)
	if !ok {
		return nil, "unsupported"
	}
	readCtx, cancel := context.WithTimeout(ctx, machineStatsTimeout)
	defer cancel()
	stats, err := viewer.MachineStats(readCtx)
	switch {
	case err == nil:
		m.machineFailures.record(target, nil)
		return &stats, ""
	case errors.Is(err, platforms.ErrUnsupported):
		return nil, "unsupported"
	case errors.Is(err, platforms.ErrRemoteOffline), ctx.Err() != nil:
		// Expected: the owner dropped or the browser went away.
		return nil, "unavailable"
	default:
		m.machineFailures.record(target, err)
		return nil, "unavailable"
	}
}
