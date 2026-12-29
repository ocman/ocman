package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"time"

	"github.com/ocman/ocman/internal/autoapprove"
	"github.com/ocman/ocman/internal/hostsvc"
	"github.com/ocman/ocman/internal/module"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/platforms/identity"
	"github.com/ocman/ocman/internal/platforms/owned"
	"github.com/ocman/ocman/internal/sessioncatalog"
	"github.com/ocman/ocman/internal/sessionlifecycle"
	"github.com/ocman/ocman/internal/sessionrefrecovery"
	"github.com/ocman/ocman/internal/sessiontitles"
	"github.com/ocman/ocman/internal/taskmod"
	"github.com/ocman/ocman/internal/tasksvc"
	log "github.com/sirupsen/logrus"
)

func (s *Server) publicSessionURL(_ context.Context, platform, id string) (string, error) {
	return s.publicURL("/session/" + url.PathEscape(id) + "?platform=" + url.QueryEscape(platform)), nil
}

func (s *Server) conversationReadHeader(w http.ResponseWriter, adapter platforms.Platform, detail *platforms.SessionDetail) {
	source := detail.ConversationSource
	if source == "" {
		source = "platform-live"
	}
	if owner, _ := platforms.SplitPlatformID(string(adapter.ID())); owner != "" {
		source = "remote"
	}
	w.Header().Set("X-Ocman-Conversation-Source", source)
}

// resourceSessions lists catalogue rows for a resource owner. The local host
// reports "local", while this machine's catalogue rows use its instance owner.
func (s *Server) resourceSessions(ctx context.Context, owner string, limit, offset int) ([]sessioncatalog.Session, error) {
	catalogue, err := sessioncatalog.New(s.stateDB)
	if err != nil {
		return nil, err
	}
	if owner == "local" {
		owner = s.historyOwner
	}
	return catalogue.List(ctx, owner, limit, offset)
}

type newSessionTarget = sessionlifecycle.Target

func (s *Server) ensureProjectForCreate(w http.ResponseWriter, r *http.Request, platform, directory string) (hostsvc.Host, string, bool) {
	return s.sessionLifecycleModule().EnsureProjectForCreate(w, r, platform, directory)
}

func remoteIDForPlatform(platform string) string {
	if remoteID, _ := platforms.SplitPlatformID(platform); remoteID != "" {
		return remoteID
	}
	return "local"
}

func (s *Server) taskManager() *tasksvc.Manager {
	return s.tasks.get(func() *tasksvc.Manager { return tasksvc.New(s.stateDB, 4) })
}

func (s *Server) backgroundTasksModule() *taskmod.Module {
	return taskmod.New(s.taskManager()).UseOwners(func() map[string]tasksvc.Reader {
		readers := map[string]tasksvc.Reader{}
		for id, host := range s.router().Remotes() {
			if tasks, ok := host.(hostsvc.BackgroundTaskHost); ok {
				readers[id] = tasks.BackgroundTaskReader()
			}
		}
		return readers
	})
}

// BackgroundTaskReader supplies only owner-local observations to remote RPCs.
func (s *Server) BackgroundTaskReader() tasksvc.Reader { return s.taskManager() }

func (s *Server) historySessionPublicID(ctx context.Context, instance, reference string) (string, error) {
	canonical := s.registry != nil && s.registry.CanonicalSessionIDs()
	helper := s.historyAnalytics != nil && instance != "" && instance == s.historyAnalytics.Helpers
	if canonical && !helper && !identity.IsSessionID(reference) {
		return "", platforms.ErrHistoryUnavailable
	}
	if !canonical && !helper {
		return reference, nil
	}
	if s.historyAnalytics == nil || s.historyAnalytics.Store == nil {
		return "", platforms.ErrHistoryUnavailable
	}
	if helper {
		return s.historyAnalytics.Store.HelperUsageSession(ctx, s.historyOwner, reference)
	}
	catalogue, err := sessioncatalog.New(s.stateDB)
	if err != nil {
		return "", err
	}
	return owned.HistoryReference(ctx, catalogue, s.historyAnalytics.Store, instance, reference)
}

func permissionPolicyParent(ctx context.Context, adapter platforms.Platform, id string) (string, error) {
	session, err := platforms.ReadSessionSummary(ctx, adapter, id)
	if err != nil {
		return "", err
	}
	if session == nil {
		return "", platforms.ErrNotFound
	}
	return session.ParentID, nil
}

func (s *Server) SessionPermissionPolicy(ctx context.Context, adapter platforms.Platform, id string, rules *[]platforms.PermissionRule) (*autoapprove.PermissionPolicy, error) {
	return s.autoapproveModule().SessionPermissionPolicy(ctx, adapter, id, rules)
}

// SessionAutoApprove serves the owner side of a hub's per-session toggle.
func (s *Server) SessionAutoApprove(ctx context.Context, adapter platforms.Platform, id string, enabled *bool) (autoapprove.AutoApproveState, error) {
	return s.autoapproveModule().SessionAutoApprove(ctx, adapter, id, enabled)
}

func (s *Server) firstPromptAdded(ctx context.Context, e module.FirstPromptAdded) {
	s.bus().PublishFirstPromptAdded(ctx, e)
}

func (s *Server) sessionTitlesModule() *sessiontitles.Module {
	return s.sessionTitles.get(func() *sessiontitles.Module {
		return sessiontitles.NewModule(sessiontitles.Deps{
			Lookup: func(id string) (platforms.Platform, bool) {
				if s.registry == nil {
					return nil, false
				}
				return s.registry.Get(platforms.ID(id))
			},
			Rename: func(ctx context.Context, id string, req platforms.RenameSessionRequest) error {
				return s.sessions.Rename(ctx, id, req)
			},
			Changed: func(platform, id string) {
				payload, _ := json.Marshal(map[string]string{"platform": platform, "sessionID": id})
				s.broadcastGlobalEvent("ocman.session.changed", payload)
			},
		})
	})
}

func (s *Server) enrichSessionCreator(ctx context.Context, platform, sessionID string, detail *platforms.SessionDetail) {
	if s.stateDB == nil {
		return
	}
	// MCP launches are recorded by the launching hub, including remote targets.
	// Use the compound platform key, never another machine's unscoped identity.
	creator, err := s.stateDB.GetSessionCreator(ctx, platform, sessionID)
	if err != nil {
		level := log.WarnLevel
		if errors.Is(err, context.Canceled) {
			level = log.DebugLevel
		}
		log.WithError(err).Log(level, "reading session creator")
		return
	}
	// This is provenance held by the MCP-serving hub, not native owner ancestry.
	if creator != nil {
		detail.Creator = &platforms.SessionCreator{
			Platform: creator.CreatorPlatform, SessionID: creator.CreatorSessionID, Origin: creator.CreatorOrigin, CreatedAt: creator.CreatedAt,
		}
		if detail.Session != nil {
			detail.Session.Creator = detail.Creator
		}
	}
}

// mountSessionRoutes registers the core /api/session/... endpoints. Feature
// modules mount their own session patterns (lifecycle actions, queue,
// shares, auto-approve) on the same mux.
func (s *Server) mountSessionRoutes(mux *http.ServeMux) {
	for _, route := range []struct {
		pattern string
		handler http.HandlerFunc
	}{
		// Non-session reserved sub-paths (no {id}).
		{"POST /api/session/archive", s.handleArchiveSession},
		{"POST /api/session/seen", s.handleSeenSession},
		{"POST /api/session/pin", s.handlePinSession},

		{"GET /api/session/{id}", s.handleSession},
		{"GET /api/session/{id}/agents", s.handleSessionAgents},
		{"GET /api/session/{id}/commands", s.handleSessionCommands},
		{"GET /api/session/{id}/skill-files", s.handleSessionSkillFiles},
		{"GET /api/session/{id}/models", s.handleSessionModels},
		{"GET /api/session/{id}/changes", s.handleSessionChanges},
		{"GET /api/session/{id}/info", s.handleSessionInfo},
		{"GET /api/session/{id}/permissions", s.handleSessionPermissions},
		{"GET /api/session/{id}/questions", s.handleSessionQuestions},
		{"GET /api/session/{id}/tasks", s.handleSessionTasks},

		{"POST /api/session/{id}/questions/{qid}", s.handleSessionQuestion},
		{"POST /api/session/{id}/questions/{qid}/reject", s.handleSessionQuestion},
		{"POST /api/session/{id}/permissions/{pid}", s.handleSessionPermission},
	} {
		mux.HandleFunc(route.pattern, s.withOwnedSessionPath(s.requireAuth(route.handler)))
	}
	mux.HandleFunc("POST /api/session/{id}/message", s.requireAuth(s.deliverOnce(s.withOwnedSessionPath(s.handleSessionMessage))))
}

func (s *Server) runSessionSearchBackfill(ctx context.Context) {
	runSessionSearchBackfill(ctx, s.historyAnalytics.Store.BackfillSessionSearch)
}

func runSessionSearchBackfill(ctx context.Context, batch func(context.Context) (bool, error)) {
	for ctx.Err() == nil {
		delay := 50 * time.Millisecond
		done := false
		module.RunWithRecover("session search backfill", func() {
			var err error
			done, err = batch(ctx)
			if err != nil && ctx.Err() == nil {
				log.WithError(err).Error("backfill session search index")
				delay = 10 * time.Second
				done = false
			}
		})
		if done {
			return
		}
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}

func (s *Server) sessionRecoveryModule() *sessionrefrecovery.Module {
	if s.stateDB == nil || s.registry == nil || !s.registry.CanonicalSessionIDs() {
		return nil
	}
	return s.sessionRecoveryMod.get(func() *sessionrefrecovery.Module {
		references, err := owned.NewReferences(s.stateDB)
		if err != nil {
			return nil
		}
		return sessionrefrecovery.New(sessionrefrecovery.Deps{
			Scopes: func() []string {
				var scopes []string
				for _, p := range s.registry.Platforms() {
					if owner, _ := platforms.SplitPlatformID(string(p.ID())); owner != "" && owned.CanonicalSessionIDs(p) {
						scopes = append(scopes, string(p.ID()))
					}
				}
				return scopes
			},
			Resolve: func(ctx context.Context, scope string) (int, error) {
				if s.sessions == nil {
					return 0, platforms.ErrHistoryUnavailable
				}
				return s.sessions.RecoverSessionReferences(ctx, references, scope)
			},
			RequestReload: s.platformSettingsModule().RequestRecoveryReload,
			OnError: func(scope string, err error) {
				log.WithError(err).WithField("platform", scope).Warn("session reference owner recovery will retry")
			},
		})
	})
}

func (s *Server) recordAgentWait(platform, session string, update func(context.Context) error) {
	if s.stateDB == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := update(ctx); err != nil {
		log.WithError(err).WithFields(log.Fields{"platform": platform, "session_id": session}).Warn("recording agent user wait")
	}
}

func (s *Server) onPromptNeedsUser(platform, session, kind, request string) {
	if (kind == "permission" || kind == "question") && session != "" && request != "" {
		s.recordAgentWait(platform, session, func(ctx context.Context) error {
			return s.stateDB.StartAgentUserWait(ctx, platform, session, kind, request, time.Now().UnixMilli())
		})
	}
	s.conversationPromptNeedsUser(platform, session, kind, request)
	// A deferred permission becomes notifiable only now; no session event says
	// so. Publishing an invalidation for an owned session also reaches a
	// connected hub through the remote change stream, which wakes its check.
	s.wakeNotifications()
	if owner, _ := platforms.SplitPlatformID(platform); owner == "" {
		s.broadcastSessionPatch(platform, session, nil)
	}
}

func (s *Server) onAgentPromptResolved(platform, session, kind, request string) {
	s.recordAgentWait(platform, session, func(ctx context.Context) error {
		return s.stateDB.ResolveAgentUserWait(ctx, platform, session, kind, request, time.Now().UnixMilli())
	})
}

func (s *Server) onAgentWaitIdle(platform, session string) {
	s.recordAgentWait(platform, session, func(ctx context.Context) error {
		return s.stateDB.ResolveSessionUserWaits(ctx, platform, session, time.Now().UnixMilli())
	})
}
