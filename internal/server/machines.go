package server

import (
	"context"
	"os"
	"strconv"
	"strings"

	log "github.com/sirupsen/logrus"

	"github.com/ocman/ocman/internal/remote"
	"github.com/ocman/ocman/internal/resourcemod"
)

// machineTargets lists this machine, then every enabled configured remote.
// A remote is online only while its Host is registered with the router.
func (s *Server) machineTargets(ctx context.Context) []resourcemod.MachineTarget {
	name, _ := os.Hostname()
	name, _, _ = strings.Cut(name, ".")
	targets := []resourcemod.MachineTarget{{RemoteID: "local", Name: name, Local: true, Host: s.router().Local()}}
	if s.remotes == nil {
		return targets
	}
	statuses, err := s.remotes.List(ctx)
	if err != nil {
		log.WithError(err).Warn("machines: list remotes")
		return targets
	}
	return append(targets, s.remoteMachineTargets(statuses)...)
}

func (s *Server) remoteMachineTargets(statuses []remote.RemoteStatus) []resourcemod.MachineTarget {
	connected := s.router().Remotes()
	var targets []resourcemod.MachineTarget
	for _, st := range statuses {
		if !st.Enabled {
			continue
		}
		target := resourcemod.MachineTarget{RemoteID: st.RemoteID, Name: st.Hostname, LastSeen: st.LastSeen}
		if target.RemoteID == "" {
			target.RemoteID = "remote-" + strconv.FormatInt(st.LocalID, 10)
		} else if host, ok := connected[st.RemoteID]; ok {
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
