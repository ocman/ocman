package server

import (
	"context"

	"github.com/ocman/ocman/internal/diagnostics"
	"github.com/ocman/ocman/internal/platforms"
)

// diagnosticsModule is stateless, so it is rebuilt on each call.
func (s *Server) diagnosticsModule() *diagnostics.Module {
	return diagnostics.NewModule(diagnostics.Deps{
		Version: func() string { return s.version },
		LogPath: func() string { return s.logPath },
		Started: s.startTime,
		Checks:  s.doctorChecks,
		Platforms: func() []string {
			var out []string
			for _, p := range s.registry.Platforms() {
				// The kind, never a connection's name, which the user chose.
				out = append(out, string(p.ID())+" ("+string(platforms.NativeKind(p))+")")
			}
			return out
		},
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
