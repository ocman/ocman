package server

import (
	"context"
	"net/http"

	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/projectsmod"
	"github.com/ocman/ocman/internal/sessionhandoff"
)

func (s *Server) sessionPermissionDefaults(ctx context.Context, dir, owner string) ([]platforms.PermissionRule, error) {
	defaults, err := projectsmod.LoadDefaults(ctx, s.stateDB, dir, owner)
	if err != nil || defaults == nil {
		return nil, err
	}
	return defaults.PermissionRules()
}

func (s *Server) handoffModule() *sessionhandoff.Module {
	return s.sessionHandoff.get(func() *sessionhandoff.Module {
		return &sessionhandoff.Module{Deps: sessionhandoff.Deps{
			Store: s.stateDB, Lookup: func(id platforms.ID) (platforms.Platform, bool) { return s.registry.Get(id) },
			Queued: func(ctx context.Context, p, id string) (bool, error) {
				q, err := s.queueModule().Queued(ctx, p, id)
				return len(q) > 0, err
			},
			Create: func(w http.ResponseWriter, r *http.Request, p string, req platforms.CreateSessionRequest) (*platforms.CreateSessionResponse, error) {
				_, port, ok := s.ensureProjectForCreate(w, r, p, req.Directory)
				if !ok {
					return nil, nil
				}
				req.Port = port
				rules, err := s.sessionPermissionDefaults(r.Context(), req.Directory, remoteIDForPlatform(p))
				if err != nil {
					return nil, err
				}
				return s.sessions.CreateConfigured(r.Context(), p, req, rules)
			}}}
	})
}
