package server

import (
	"cmp"
	"context"
	"slices"

	"github.com/ocman/ocman/internal/diagnostics"
	"github.com/ocman/ocman/internal/platformconnections"
	"github.com/ocman/ocman/internal/platforms"
)

// diagnosticsModule is stateless, so it is rebuilt on each call.
func (s *Server) diagnosticsModule() *diagnostics.Module {
	return diagnostics.NewModule(diagnostics.Deps{
		Version:   func() string { return s.version },
		LogPath:   func() string { return s.logPath },
		Started:   s.startTime,
		Checks:    s.doctorChecks,
		Platforms: s.diagnosticsPlatforms,
		Remotes: func(ctx context.Context) ([]diagnostics.Remote, error) {
			if s.remotes == nil {
				return nil, nil
			}
			rows, err := s.remotes.List(ctx)
			out := make([]diagnostics.Remote, 0, len(rows))
			for _, r := range rows {
				out = append(out, diagnostics.Remote{
					Enabled: r.Enabled, Health: r.Health, ProtocolVersion: r.ProtocolVersion,
					Address: r.Address, Names: []string{r.DisplayName, r.Hostname},
				})
			}
			return out, err
		},
	})
}

// diagnosticsPlatforms lists every platform ID that the log can hold with its
// kind, never with a connection's name, which the user chose. It returns the
// registered ones even when the saved connections cannot be read.
func (s *Server) diagnosticsPlatforms(ctx context.Context) ([]diagnostics.Platform, error) {
	kinds := s.registry.Kinds()
	states := make(map[platforms.ID]string, len(kinds))
	for id := range kinds {
		states[id] = "unavailable"
		if remote, _ := platforms.SplitPlatformID(string(id)); remote != "" {
			states[id] = "disconnected"
		}
	}
	for _, e := range s.registry.Entries() {
		states[e.Key] = platformState(ctx, e)
	}
	var err error
	if s.connectionStore != nil {
		var saved []platformconnections.Connection
		saved, err = s.connectionStore.All(ctx)
		for _, c := range saved {
			id := platforms.ID(c.ID)
			kinds[id] = platforms.ID(c.Kind)
			switch {
			case c.Removed:
				states[id] = "removed"
			case !c.Enabled:
				states[id] = "disabled"
			case states[id] == "": // never registered, because it failed to start
				states[id] = "unavailable"
			}
		}
	}
	out := make([]diagnostics.Platform, 0, len(kinds))
	for id, kind := range kinds {
		out = append(out, diagnostics.Platform{ID: string(id), Kind: string(kind), State: states[id]})
	}
	slices.SortFunc(out, func(a, b diagnostics.Platform) int {
		return cmp.Or(cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.ID, b.ID))
	})
	return out, err
}

// platformState tells a working platform from one whose saved sessions can only
// be browsed, which Available does not.
func platformState(ctx context.Context, e platforms.RegistryEntry) string {
	if remote, _ := platforms.SplitPlatformID(string(e.Key)); remote != "" {
		return "connected" // whether it works is in the report of that machine
	}
	browsable := e.Platform.Available(ctx)
	if native, ok := e.Platform.(interface{ NativeAvailable(context.Context) bool }); ok && !native.NativeAvailable(ctx) && browsable {
		return "unavailable, history only"
	}
	if browsable {
		return "available"
	}
	return "unavailable"
}
