package server

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/forge"
	"github.com/ocman/ocman/internal/hostsvc"
	"github.com/ocman/ocman/internal/httpx"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/prworkflow"
	"github.com/ocman/ocman/internal/remote"
	"github.com/ocman/ocman/internal/sessioncatalog"
	"github.com/ocman/ocman/internal/sourcecontrol"
	"github.com/ocman/ocman/internal/state"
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
			Caller:         s.prToolCaller,
			Output:         s.prOutput,
			DB:             s.stateDB, Target: s.prTarget, Owner: s.prOwner, ResolveForge: s.resolveForge, Ready: s.prWatchReady,
			Remote:          s.remotePRWorkflow,
			SidebarLinks:    s.cachedPRSidebarLinks,
			Conversation:    s.prConversation,
			Platform:        s.prPlatform,
			Platforms:       s.prPlatforms,
			Machines:        s.prMachines,
			SessionTitle:    s.prSessionTitle,
			SessionsCreated: s.prSessionsCreated,
			AdmitChange: func(ctx context.Context, id string) (func(), error) {
				_, release, err := s.admitConversation(ctx, id)
				return release, err
			},
			Execution:       s.prExecution,
			MetadataUpdated: func([]prworkflow.Link) { s.broadcastPRMetadataUpdated() },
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

// prSessionTitle reads committed state only: a switched conversation's title
// comes from its active execution.
func (s *Server) prSessionTitle(ctx context.Context, platform, id string) string {
	if a, err := s.handoffModule().ActiveCommitted(ctx, id); err == nil && a.Root != "" {
		if owner, _ := platforms.SplitPlatformID(a.Platform); owner != "" {
			return ""
		}
		platform, id = a.Platform, a.Binding
	}
	if row, err := s.sessionMetadata(ctx, platform, id); err == nil && row != nil {
		return row.Title
	}
	return ""
}

// prSessionsCreated reads the retained history, which prefers the platform's own
// time. The session catalogue is less exact: it keeps the time of discovery even
// when the history learns the real start later.
func (s *Server) prSessionsCreated(ctx context.Context, ids []string) (map[string]time.Time, error) {
	if s.historyAnalytics == nil || s.historyAnalytics.Store == nil {
		return nil, nil
	}
	started, err := s.historyAnalytics.Store.SessionsCreated(ctx, ids)
	if err != nil {
		return nil, err
	}
	created := make(map[string]time.Time, len(started))
	for id, at := range started {
		created[id] = time.UnixMilli(at).UTC()
	}
	return created, nil
}

// prMachines includes enabled remotes that are disconnected, so the overview
// can say whose pull requests are missing.
func (s *Server) prMachines(ctx context.Context) ([]prworkflow.Machine, error) {
	if s.stateDB == nil || s.remotes == nil {
		return nil, nil
	}
	remotes, err := s.stateDB.ListRemotes(ctx)
	if err != nil {
		return nil, err
	}
	served := map[string][]string{}
	for _, entry := range s.registry.Entries() {
		if owner, _ := platforms.SplitPlatformID(string(entry.Key)); owner != "" {
			served[owner] = append(served[owner], string(entry.Key))
		}
	}
	return publishedPRMachines(remotes, served, s.remotes.PublishedHost), nil
}

// publishedPRMachines gives each configuration the platforms published for it.
// Its stored instance ID is not enough: a clone refused as a duplicate has the
// same one, and must not borrow the accepted connection's sessions.
func publishedPRMachines(remotes []state.Remote, served map[string][]string, published func(int64) (hostsvc.Host, string, bool)) []prworkflow.Machine {
	var machines []prworkflow.Machine
	for _, r := range remotes {
		if !r.Enabled {
			continue
		}
		machine := prworkflow.Machine{ID: r.RemoteID, Name: cmp.Or(r.DisplayName, r.Hostname, r.Address),
			AgentName: agentMachineName(r.DisplayName, r.Hostname, r.Address, r.LocalID)}
		if _, id, ok := published(r.LocalID); ok {
			machine.ID, machine.Platforms = id, served[id]
		} else if r.LastHealth == string(remote.HealthDuplicateID) {
			machine.ID = "" // It belongs to the accepted machine, also while that is offline.
		}
		machines = append(machines, machine)
	}
	return machines
}

// broadcastPRMetadataUpdated tells clients that a slow sidebar PR lookup
// finished. The global event stream needs a login but not a loopback peer,
// while the sidebar route is local-only, so the signal carries no PR, repository
// or session identifiers: clients re-read through the guarded route.
func (s *Server) broadcastPRMetadataUpdated() {
	s.broadcastGlobalEvent("ocman.pr.metadata", []byte(`{}`))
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

// prPlatform names the platform a conversation is active on from its ID alone:
// its switch history, else the connection its catalogue entry was recorded on.
// It returns "" when no connection serves the session now.
func (s *Server) prPlatform(ctx context.Context, id string) (string, error) {
	if a, err := s.handoffModule().ActiveCommitted(ctx, id); err != nil || a.Root != "" {
		return a.Platform, err
	}
	row, err := s.canonicalSessionRow(ctx, id)
	if errors.Is(err, sessioncatalog.ErrNotFound) || errors.Is(err, sessioncatalog.ErrInvalid) {
		return s.prAdapterPlatform(ctx, id), nil
	}
	if err != nil {
		return "", err
	}
	return s.prRowPlatform(ctx, row)
}

// prAdapterPlatform names the platform of a session without a catalogue entry.
// Without canonical identities only the adapters know their sessions.
func (s *Server) prAdapterPlatform(ctx context.Context, id string) string {
	if s.registry.CanonicalSessionIDs() {
		return ""
	}
	p, ok := s.registry.PlatformForSession(ctx, id)
	if !ok {
		return ""
	}
	key, _ := s.registry.KeyFor(p)
	return string(key)
}

// prRowPlatform depends only on the row's owner, platform and source, so
// prPlatforms resolves each combination once.
func (s *Server) prRowPlatform(ctx context.Context, row sessioncatalog.Session) (string, error) {
	_, key, err := s.registry.ResolveCanonicalSource(ctx, row.OwnerID, row.Platform, row.SourceKey)
	if err == nil {
		return string(key), nil
	}
	if !errors.Is(err, platforms.ErrNotFound) && !errors.Is(err, platforms.ErrPlatformUnreachable) {
		return "", fmt.Errorf("resolving the session's connection: %w", err)
	}
	if s.historyOwner != "" && row.OwnerID != s.historyOwner {
		// Its machine is disconnected. Name it, so nothing falls back to this one.
		return platforms.CompoundPlatformID(row.OwnerID, row.Platform), nil
	}
	legacy, _ := s.legacySessionPlatform("", row)
	return legacy, nil
}

// prPlatforms is prPlatform for many conversations. It reads the switch history
// and the catalogue once each, not once per conversation. One that cannot be
// resolved fails them all. IDs without a platform are left out.
func (s *Server) prPlatforms(ctx context.Context, ids []string) (map[string]string, error) {
	active, err := s.handoffModule().ActivePlatforms(ctx, ids)
	if err != nil {
		return nil, err
	}
	out := make(map[string]string, len(ids))
	var unswitched []string
	for _, id := range ids {
		if platform, ok := active[id]; ok {
			out[id] = platform
		} else {
			unswitched = append(unswitched, id)
		}
	}
	if len(unswitched) == 0 {
		return out, nil
	}
	rows, err := s.canonicalSessionRows(ctx, unswitched)
	if err != nil {
		return nil, err
	}
	type source struct{ owner, platform, key string }
	resolved := map[source]string{}
	for _, id := range unswitched {
		row, ok := rows[id]
		if !ok {
			if platform := s.prAdapterPlatform(ctx, id); platform != "" {
				out[id] = platform
			}
			continue
		}
		from := source{row.OwnerID, row.Platform, row.SourceKey}
		platform, known := resolved[from]
		if !known {
			if platform, err = s.prRowPlatform(ctx, row); err != nil {
				return nil, err
			}
			resolved[from] = platform
		}
		if platform != "" {
			out[id] = platform
		}
	}
	return out, nil
}

// prExecution names the active execution of a switched conversation, by which
// its owner resolves it.
func (s *Server) prExecution(ctx context.Context, t prworkflow.Target) (string, error) {
	a, err := s.handoffModule().Active(ctx, t.SessionID)
	if err != nil || a.Root == "" {
		return "", err
	}
	return a.Binding, nil
}

// prTarget names the conversation, not an execution: links made through any
// execution of a switched conversation are stored under its Ocman ID, which
// no switch changes.
func (s *Server) prTarget(w http.ResponseWriter, r *http.Request, id string) (prworkflow.Target, bool) {
	httpx.AddLogFields(w, log.Fields{"session_id": id, "platform": r.URL.Query().Get("platform")})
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
	} else if r.URL.Query().Get("platform") == "" {
		platform, err := s.prPlatform(r.Context(), id)
		if err != nil {
			httpx.ServerError(w, "resolving the session's platform", err)
			return prworkflow.Target{}, false
		}
		r = r.Clone(r.Context())
		query := r.URL.Query()
		query.Set("platform", platform)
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
		// Links are keyed by the conversation; a remote owner resolves the
		// session by its active execution.
		t.SessionID, t.Execution = a.Root, a.Binding
	}
	if _, err := s.prOwner(r.Context(), t); err != nil {
		httpx.Unavailable(w, err, "Session owner disconnected")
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
		// Archiving a session does not stop its opt-in PR watch.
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
	return err == nil && life != nil && !life.ReadOnly && !life.External && life.Status != db.StatusBusy && life.Status != db.StatusLimited
}

func (s *Server) linkLaunchedPR(ctx context.Context, platform, id, dir, owner, remote string, number int, pr *forge.PR) {
	if err := s.prWorkflowModule().LinkCreated(ctx, prworkflow.Target{Platform: platform, SessionID: id, Directory: dir, RemoteID: owner}, remote, number, pr); err != nil {
		log.WithError(err).WithFields(log.Fields{"platform": platform, "session_id": id, "directory": dir, "remote_id": owner, "number": number}).Warn("linking launched PR session")
	}
}
