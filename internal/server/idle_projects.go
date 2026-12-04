package server

import (
	"github.com/ocman/ocman/internal/hostsvc"
	"github.com/ocman/ocman/internal/idleprojects"
	"github.com/ocman/ocman/internal/platforms"
)

func (s *Server) idleProjectsModule() *idleprojects.Module {
	return s.idleProjects.get(func() *idleprojects.Module {
		if s.stateDB == nil {
			return nil
		}
		return idleprojects.New(idleprojects.Deps{Store: s.stateDB, Targets: s.idleProjectTargets})
	})
}

func (s *Server) idleProjectTargets() []idleprojects.Target {
	if s.registry == nil {
		return nil
	}
	var targets []idleprojects.Target
	for _, platform := range s.registry.Platforms() {
		runtime, _ := platform.(hostsvc.IdleProjectRuntime)
		if provider, ok := platform.(hostsvc.PlatformServiceProvider); ok {
			runtime = provider.HostServices().Idle
		}
		// The sweep derives candidates from the compact local projection, so a
		// runtime without one (e.g. an unowned transport under test) is never
		// a culling target.
		if _, projected := platform.(platforms.SidebarReader); runtime == nil || !projected {
			continue
		}
		targets = append(targets, idleprojects.Target{Platform: platform, Runtime: runtime})
	}
	return targets
}
