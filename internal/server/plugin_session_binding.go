package server

import (
	"cmp"
	"context"
	"fmt"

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

// storedPluginSessions versions the stored history and recorded failures of
// each conversation's active execution, in one query per store. Sessions on
// another machine are left out: their history is stored there.
func (s *Server) storedPluginSessions(ctx context.Context, sessions []pluginsmod.SessionKey) (map[pluginsmod.SessionKey]pluginsmod.StoredSession, error) {
	if s.stateDB == nil || s.historyAnalytics == nil || s.historyAnalytics.Store == nil {
		return nil, nil
	}
	ids := make([]string, 0, len(sessions))
	for _, session := range sessions {
		ids = append(ids, session.Session)
	}
	bindings, err := s.handoffModule().BindingsCommitted(ctx, ids)
	if err != nil {
		return nil, err
	}
	active := make(map[string]string, len(bindings))
	for _, b := range bindings {
		active[b.Root] = b.Binding
		ids = append(ids, b.Binding)
	}
	versions, err := s.historyAnalytics.Store.SessionVersions(ctx, ids)
	if err != nil {
		return nil, err
	}
	failures, err := s.stateDB.TurnFailureMarks(ctx)
	if err != nil {
		return nil, err
	}
	stored := make(map[pluginsmod.SessionKey]pluginsmod.StoredSession, len(sessions))
	for _, key := range sessions {
		if isRemotePlatformID(key.Platform) {
			continue
		}
		id := cmp.Or(active[key.Session], key.Session)
		version, ok := versions[id]
		if !ok {
			continue
		}
		failure := failures[id]
		stored[key] = pluginsmod.StoredSession{
			Session: id,
			Version: fmt.Sprintf("1:%s:%d:%d:%d:%d", id, version.Revision, version.UpdatedAt, failure.Count, failure.Latest),
			At:      max(version.UpdatedAt, failure.Latest),
		}
	}
	return stored, nil
}
