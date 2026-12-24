package server

import (
	"net/http"

	"github.com/ocman/ocman/internal/gitmod"
	"github.com/ocman/ocman/internal/hostsvc"
	"github.com/ocman/ocman/internal/httpx"
	"github.com/ocman/ocman/internal/platforms"
)

// gitModule is stateless, so it is rebuilt on each call. Permission
// inheritance and the first send stay the server's shared session paths.
func (s *Server) gitModule() *gitmod.Module {
	return gitmod.NewModule(gitmod.Deps{
		Owner:           s.resolveOwner,
		ForDir:          func(dir string) hostsvc.Host { return s.router().ForDir(dir) },
		ResolvePlatform: s.worktreePlatform,
		InheritPermissions: func(r *http.Request, platform, parentSessionID string) func(string) (int, string) {
			in := s.buildInheritedPermissions(r, platform, parentSessionID)
			return func(child string) (int, string) { return s.applyInheritedPermissions(r, in, child) }
		},
		SendNow:   s.sendNow,
		OnGitInfo: s.persistSidebarBranches,
	})
}

// worktreePlatform resolves a worktree session's platform. A
// launch naming a parent session splits onto the parent's platform, not the default.
func (s *Server) worktreePlatform(r *http.Request, host hostsvc.Host, requested, model, parentSessionID string) (string, string, error) {
	if requested == "" {
		requested = httpx.PlatformHint(r)
	}
	if requested == "" && model == "" && parentSessionID != "" {
		if s.registry == nil {
			return "", "", platforms.ErrPlatformUnreachable
		}
		parent, ok := s.registry.PlatformForSession(r.Context(), parentSessionID)
		if !ok {
			return "", "", platforms.ErrNotFound
		}
		key, ok := s.registry.KeyFor(parent)
		if !ok {
			return "", "", platforms.ErrPlatformUnreachable
		}
		if string(key) != platformForHost(host, string(key.Base())) {
			return "", "", platforms.ErrNotFound
		}
		requested = string(key)
	}
	return s.createPlatform(r.Context(), host, requested, model)
}
