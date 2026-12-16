package server

import (
	"context"
	"fmt"
	"net/http"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/forge"
	"github.com/ocman/ocman/internal/hostsvc"
	"github.com/ocman/ocman/internal/httpx"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/prworkflow"
	"github.com/ocman/ocman/internal/sourcecontrol"
	log "github.com/sirupsen/logrus"
)

func (s *Server) sourceControlModule() *sourcecontrol.Module {
	return s.sourceControlMod.get(func() *sourcecontrol.Module {
		return sourcecontrol.New(sourcecontrol.Deps{DB: s.stateDB, Discover: func() []sourcecontrol.Discovered { return s.integrations.Connections() }, Rediscover: func() []sourcecontrol.Discovered { return discoverForgeClients().Connections() }})
	})
}

func (s *Server) prWorkflowModule() *prworkflow.Module {
	return s.prWorkflowMod.get(func() *prworkflow.Module {
		return prworkflow.New(prworkflow.Deps{
			ProjectHandler: s.projectForgeModule().PRToolHandler(),
			FindSessions:   s.prToolSessions,
			DB:             s.stateDB, Target: s.prTarget, Owner: s.prOwner, ResolveForge: s.resolveForge, Ready: s.prWatchReady,
			Remote:       s.remotePRWorkflow,
			SidebarLinks: s.cachedPRSidebarLinks,
			Conversation: s.prConversation,
			AdmitChange: func(ctx context.Context, id string) (func(), error) {
				_, release, err := s.admitConversation(ctx, id)
				return release, err
			},
			Execution: s.prExecution,
			Changed: func(platform, sessionID string) {
				s.broadcastSessionPatch(platform, sessionID, nil)
			},
			Enqueue: func(ctx context.Context, platform string, req platforms.SendMessageRequest) error {
				route, err := s.prWatchRoute(ctx, platform, req.SessionID)
				if err != nil {
					return err
				}
				// Readiness already waits for completion. Let the queue deliver now
				// rather than holding the notice for an idle edge that may never come.
				return s.enqueueConversation(ctx, route, false, req)
			},
		})
	})
}

func (s *Server) remotePRWorkflow(t prworkflow.Target) (platforms.PullRequestWorkflow, error) {
	owner, _ := platforms.SplitPlatformID(t.Platform)
	if owner == "" {
		return nil, nil
	}
	p, ok := s.registry.Get(platforms.ID(t.Platform))
	if !ok {
		return nil, platforms.ErrRemoteOffline
	}
	workflow, ok := p.(platforms.PullRequestWorkflow)
	if !ok {
		return nil, platforms.ErrUnsupported
	}
	return workflow, nil
}

// RemotePullRequestOperation is invoked only after remote RPC authentication.
func (s *Server) RemotePullRequestOperation(ctx context.Context, platform string, req platforms.PullRequestRequest) platforms.PullRequestResponse {
	return s.prWorkflowModule().Operation(ctx, platform, req)
}

// prConversation names the storage key of a local snapshot read: the public
// root on its active platform once the conversation has switched.
func (s *Server) prConversation(ctx context.Context, platform, id string) (string, string, error) {
	// A passive snapshot reads committed state, like the link query after it,
	// and never waits for a switch holding the writer.
	a, err := s.handoffModule().ActiveCommitted(ctx, id)
	if err != nil || a.Root == "" {
		return platform, id, err
	}
	if err := s.checkConversationOwner(platform, a.Platform); err != nil {
		return "", "", err
	}
	return a.Platform, a.Root, nil
}

// prExecution names the active execution of a switched conversation, as its
// owner knows it. A link not yet keyed on the active platform must wait.
func (s *Server) prExecution(ctx context.Context, t prworkflow.Target) (string, error) {
	a, err := s.handoffModule().Active(ctx, t.SessionID)
	if err != nil || a.Root == "" {
		return "", err
	}
	if a.Root != t.SessionID || a.Platform != t.Platform {
		return "", platforms.ErrNotFound
	}
	return a.Binding, nil
}

// prTarget names the conversation, not an execution: links made through any
// execution of a switched conversation are stored under its public ID on the
// active platform, and move with it on later switches.
func (s *Server) prTarget(w http.ResponseWriter, r *http.Request, id string) (prworkflow.Target, bool) {
	a, err := s.handoffModule().Active(r.Context(), id)
	if err != nil {
		httpx.ServerError(w, "reading conversation binding", err)
		return prworkflow.Target{}, false
	}
	if a.Root != "" {
		if err := s.checkConversationOwner(r.URL.Query().Get("platform"), a.Platform); err != nil {
			writeIdentityError(w, err)
			return prworkflow.Target{}, false
		}
		id = a.Binding
		r = r.Clone(r.Context())
		query := r.URL.Query()
		query.Set("platform", a.Platform)
		r.URL.RawQuery = query.Encode()
	}
	if owner, _ := platforms.SplitPlatformID(r.URL.Query().Get("platform")); owner != "" {
		if _, ok := s.router().LookupRemote(owner); !ok {
			http.Error(w, "Session owner disconnected", http.StatusServiceUnavailable)
			return prworkflow.Target{}, false
		}
	}
	p := s.resolvePlatformForSession(w, r, id)
	if p == nil {
		return prworkflow.Target{}, false
	}
	detail, err := p.Session(r.Context(), id, 1, 0)
	if err != nil || detail == nil || detail.Session == nil {
		http.Error(w, "Session unavailable", http.StatusNotFound)
		return prworkflow.Target{}, false
	}
	key, registered := s.registry.KeyFor(p)
	if !registered {
		http.Error(w, "Session owner disconnected", http.StatusServiceUnavailable)
		return prworkflow.Target{}, false
	}
	owner, _ := platforms.SplitPlatformID(string(key))
	if owner == "" {
		owner = "local"
	}
	t := prworkflow.Target{Platform: string(key), SessionID: id, Directory: detail.Session.Directory, RemoteID: owner}
	if a.Root != "" {
		// Storage and watches use the public ID; a remote owner knows only
		// the active execution.
		t.SessionID, t.Execution = a.Root, a.Binding
	}
	if _, err := s.prOwner(r.Context(), t); err != nil {
		http.Error(w, "Session owner disconnected", http.StatusServiceUnavailable)
		return prworkflow.Target{}, false
	}
	return t, true
}

func (s *Server) prOwner(_ context.Context, t prworkflow.Target) (hostsvc.Host, error) {
	owner, _ := platforms.SplitPlatformID(t.Platform)
	if owner == "" {
		if t.RemoteID != "local" {
			return nil, fmt.Errorf("owner mismatch")
		}
		return s.router().Local(), nil
	}
	if owner != t.RemoteID {
		return nil, fmt.Errorf("owner mismatch")
	}
	h, ok := s.router().LookupRemote(owner)
	if !ok {
		return nil, fmt.Errorf("owner disconnected")
	}
	return h, nil
}

func (s *Server) prWatchReady(ctx context.Context, t prworkflow.Target) bool {
	execution := t.SessionID
	if s.stateDB != nil {
		key, err := s.stateKeyFor(ctx, t.Platform, t.SessionID)
		if err != nil {
			return false
		}
		archived, err := s.stateDB.IsSessionArchived(ctx, key.Platform, key.SessionID)
		if err != nil || archived {
			return false
		}
		// A conversation is ready when its active execution is.
		a, err := s.handoffModule().Active(ctx, t.SessionID)
		if err != nil {
			return false
		}
		if a.Root != "" {
			execution = a.Binding
		}
	}
	route, err := s.prWatchRoute(ctx, t.Platform, t.SessionID)
	if err != nil {
		return false
	}
	p, ok := s.registry.Get(platforms.ID(route))
	if !ok {
		return false
	}
	reader, ok := p.(platforms.LifecycleReader)
	if !ok {
		return false
	}
	life, err := reader.SessionLifecycle(ctx, execution)
	// Waiting is a normally completed assistant turn, not a running turn.
	// Match the held queue's running gate, including quota-limited turns.
	return err == nil && life != nil && !life.ReadOnly && life.Status != db.StatusBusy && life.Status != db.StatusLimited
}

func (s *Server) linkLaunchedPR(ctx context.Context, platform, id, dir, owner, remote string, number int, pr *forge.PR) {
	if err := s.prWorkflowModule().LinkCreated(ctx, prworkflow.Target{Platform: platform, SessionID: id, Directory: dir, RemoteID: owner}, remote, number, pr); err != nil {
		log.WithError(err).Warn("linking launched PR session")
	}
}
