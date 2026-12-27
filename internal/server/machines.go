package server

import (
	"context"
	"os"
	"strconv"
	"strings"

	log "github.com/sirupsen/logrus"

	"github.com/ocman/ocman/internal/hostsvc"
	"github.com/ocman/ocman/internal/remote"
	"github.com/ocman/ocman/internal/resourcemod"
)

// machineTargets lists this machine, then every enabled configured remote.
func (s *Server) machineTargets(ctx context.Context) []resourcemod.MachineTarget {
	targets := []resourcemod.MachineTarget{{Key: "local", RemoteID: "local", Name: localMachineName(), Local: true, Host: s.router().Local()}}
	if s.remotes == nil {
		return targets
	}
	statuses, err := s.remotes.List(ctx)
	if err != nil {
		log.WithError(err).Warn("machines: list remotes")
		return targets
	}
	return append(targets, remoteMachineTargets(statuses, s.remotes.PublishedHost)...)
}

func localMachineName() string {
	name, _ := os.Hostname()
	name, _, _ = strings.Cut(name, ".")
	return name
}

// remoteMachineTargets binds each configuration row to the Host published
// for that row, keyed by its hub-local ID. Looking the instance ID up in the
// router instead would let a refused duplicate show the accepted owner's
// readings. A row that reconnected to a different instance since the status
// list was read stays offline until the next poll, so its remoteId and stats
// always describe the same owner.
func remoteMachineTargets(statuses []remote.RemoteStatus, published func(int64) (hostsvc.Host, string, bool)) []resourcemod.MachineTarget {
	var targets []resourcemod.MachineTarget
	for _, st := range statuses {
		if !st.Enabled {
			continue
		}
		target := resourcemod.MachineTarget{
			Key: "remote-" + strconv.FormatInt(st.LocalID, 10), RemoteID: st.RemoteID, Name: st.Hostname, LastSeen: st.LastSeen,
		}
		if host, id, ok := published(st.LocalID); ok && id == st.RemoteID {
			target.Host = host
		}
		for _, fallback := range []string{st.DisplayName, st.Address} {
			if target.Name == "" {
				target.Name = fallback
			}
		}
		targets = append(targets, target)
	}
	return targets
}
