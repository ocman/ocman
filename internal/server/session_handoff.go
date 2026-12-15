package server

import (
	"context"
	"net/http"

	"github.com/ocman/ocman/internal/httpx"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/projectsmod"
	"github.com/ocman/ocman/internal/sessionhandoff"
)

func (s *Server) pinBinding(w http.ResponseWriter, r *http.Request, id, hint string) (string, sessionhandoff.Segment, bool) {
	a, err := s.handoffModule().Active(r.Context(), id)
	if err != nil {
		httpx.ServerError(w, "reading pin binding", err)
		return "", a, false
	}
	if a.Root == "" {
		platform, ok := s.validateStateRequest(w, r, id, hint)
		return platform, a, ok
	}
	if err := s.checkConversationOwner(hint, a.Platform); err != nil {
		writeIdentityError(w, err)
		return "", a, false
	}
	original, err := s.handoffModule().Original(r.Context(), a.Root)
	if err != nil {
		httpx.ServerError(w, "reading pin identity", err)
		return "", a, false
	}
	return s.sessionStatePlatform(original), a, true
}

func (s *Server) checkConversationOwner(hint, active string) error {
	if hint == "" {
		return nil
	}
	owner, _ := platforms.SplitPlatformID(hint)
	target, _ := platforms.SplitPlatformID(active)
	if owner != "" {
		if _, ok := s.registry.Get(platforms.ID(hint)); !ok {
			return platforms.ErrPlatformUnreachable
		}
	}
	if owner != target {
		return platforms.ErrNotFound
	}
	return nil
}

func (s sessionMCPService) readBinding(ctx context.Context, platform, id string) (sessionhandoff.Segment, string, string, error) {
	a, err := s.server.handoffModule().Active(ctx, id)
	if err != nil || a.Root == "" {
		return a, platform, id, err
	}
	return a, a.Platform, a.Binding, s.server.checkConversationOwner(platform, a.Platform)
}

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
			Queued: s.queueModule().Held,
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
