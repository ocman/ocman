package server

import (
	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/state"
)

// sessionStatePlatform keeps durable flags on the owner/native-kind namespace.
// A connection routing key is wire identity, not a new namespace for old flags.
// This registry-only mapping adds no per-row catalogue queries to list overlays.
func (s *Server) sessionStatePlatform(route string) string {
	if s == nil || s.registry == nil {
		return route
	}
	p, ok := s.registry.Get(platforms.ID(route))
	if !ok {
		return route
	}
	return adapterStatePlatform(route, p)
}

func adapterStatePlatform(route string, p platforms.Platform) string {
	kind := eventNativeKind(p)
	owner, _ := platforms.SplitPlatformID(route)
	if owner != "" {
		return platforms.CompoundPlatformID(owner, kind)
	}
	return kind
}

// Workflow associations may explicitly pin a connection. Prefer that identity
// while retaining migrated native-key associations; only display flags require
// the native namespace unconditionally.
func (s *Server) sessionAssociationID(tags map[state.Key]string, route, id string) string {
	if value := tags[state.Key{Platform: route, SessionID: id}]; value != "" {
		return value
	}
	return tags[state.Key{Platform: s.sessionStatePlatform(route), SessionID: id}]
}

// sessionOverlayKeys returns the distinct routine/Factory identities a
// session list probes: every session and parent under both its route
// platform and its folded state platform, exactly as sessionAssociationID
// reads them. Bounding the overlay queries to these keys keeps list cost
// page-sized while tag values stay identical to the full-map read.
func (s *Server) sessionOverlayKeys(sessions []db.Session) []state.Key {
	set := make(map[state.Key]struct{}, 2*len(sessions))
	keys := make([]state.Key, 0, 2*len(sessions))
	add := func(route, id string) {
		if id == "" {
			return
		}
		for _, platform := range []string{route, s.sessionStatePlatform(route)} {
			key := state.Key{Platform: platform, SessionID: id}
			if _, ok := set[key]; ok {
				continue
			}
			set[key] = struct{}{}
			keys = append(keys, key)
		}
	}
	for i := range sessions {
		add(sessions[i].Platform, sessions[i].ID)
		add(sessions[i].Platform, sessions[i].ParentID)
	}
	return keys
}
