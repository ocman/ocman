package server

import (
	"context"

	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/platforms/identity"
	"github.com/ocman/ocman/internal/pluginsmod"
)

// pluginSessionBinding applies enqueueConversation's binding policy to plugin
// replies: a switched conversation keeps its public root on the original
// platform, while its turns run on the active binding. Any of the
// conversation's sessions resolves to the same pair.
func (s *Server) pluginSessionBinding(ctx context.Context, platform, id string) (pluginsmod.SessionBinding, error) {
	b := pluginsmod.SessionBinding{PublicPlatform: platform, PublicSession: id, Platform: platform, Session: id}
	if s.stateDB == nil || !identity.IsSessionID(id) {
		return b, nil
	}
	m := s.handoffModule()
	a, err := m.Active(ctx, id)
	if err != nil || a.Root == "" {
		return b, err
	}
	owner, _ := platforms.SplitPlatformID(platform)
	activeOwner, _ := platforms.SplitPlatformID(a.Platform)
	if owner != activeOwner {
		return b, platforms.ErrNotFound
	}
	original, err := m.Original(ctx, a.Root)
	if err != nil {
		return b, err
	}
	return pluginsmod.SessionBinding{PublicPlatform: original, PublicSession: a.Root, Platform: a.Platform, Session: a.Binding}, nil
}
