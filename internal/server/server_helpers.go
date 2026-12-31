package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/ocman/ocman/internal/asides"
	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/forge"
	"github.com/ocman/ocman/internal/httpx"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/platforms/identity"
	ocv2 "github.com/ocman/ocman/internal/platforms/opencode/apiv2"
	opencode "github.com/ocman/ocman/internal/platforms/opencode/provider"
	"github.com/ocman/ocman/internal/queuesvc"
	"github.com/ocman/ocman/internal/sessionsvc"
	"github.com/ocman/ocman/internal/sourcecontrol"
)

func (r registryRef) PlatformForCanonicalSource(ctx context.Context, owner, kind, source string) (platforms.Platform, platforms.ID, bool) {
	return r.s.registry.PlatformForCanonicalSource(ctx, owner, kind, source)
}

func (r registryRef) KeyFor(p platforms.Platform) (platforms.ID, bool) { return r.s.registry.KeyFor(p) }

func (r registryRef) ResolveLegacyScope(ctx context.Context, scope string) (platforms.ID, error) {
	return r.s.registry.ResolveLegacyScope(ctx, scope)
}

// Saved PR links use the native kind for session metadata. Execution needs the
// immutable connection key, which can differ even for newly linked sessions.
func (s *Server) prWatchRoute(ctx context.Context, scope, id string) (string, error) {
	// Conversation links are stored on the active platform under the public ID.
	if a, err := s.handoffModule().Active(ctx, id); err != nil {
		return "", err
	} else if a.Root != "" {
		return a.Platform, s.checkConversationOwner(scope, a.Platform)
	}
	if !s.registry.CanonicalSessionIDs() || !identity.IsSessionID(id) {
		return scope, nil
	}
	info, err := s.sessions.LookupSessionReference(ctx, "", id)
	if err != nil {
		return "", err
	}
	_, kind := platforms.SplitPlatformID(info.Platform)
	_, key, ok := s.registry.PlatformForCanonicalSource(ctx, info.OwnerID, kind, info.SourceKey)
	if !ok || (scope != info.Platform && scope != string(key)) {
		return "", platforms.ErrPlatformUnreachable
	}
	return string(key), nil
}

// StartupIssue is a non-fatal problem detected at startup that the
// doctor endpoint reports (e.g. a missing OpenCode database).
type StartupIssue struct {
	ID      string `json:"id"`
	Message string `json:"message"`
	Hint    string `json:"hint,omitempty"`
}

// IssueOpenCodeUnsupported is the startup issue the doctor turns into a check.
const IssueOpenCodeUnsupported = "opencode-unsupported-version"

// WithStartupIssues records the non-fatal issues found at startup.
func (s *Server) WithStartupIssues(issues ...StartupIssue) *Server {
	s.startupIssues = append(s.startupIssues, issues...)
	return s
}
func (s *Server) startupIssue(id string) (StartupIssue, bool) {
	for _, issue := range s.startupIssues {
		if issue.ID == id {
			return issue, true
		}
	}
	return StartupIssue{}, false
}

// publicURL turns an absolute in-app path into an absolute URL for a reader
// who is not on this machine. The configured -public-base-url /
// OCMAN_PUBLIC_BASE_URL wins; without it the listen address is the only thing
// left to guess with, which yields a loopback URL that only works locally.
// Callers that hand the link to a remote reader should say so in their docs.
func (s *Server) publicURL(path string) string {
	base := s.publicBaseURL
	if base == "" {
		addr := s.addr
		if addr == "" {
			addr = "localhost:8228"
		}
		if strings.HasPrefix(addr, ":") {
			addr = "localhost" + addr
		}
		base = "http://" + addr
	}
	return strings.TrimRight(base, "/") + path
}

// FileURL returns an origin-relative URL that serves the file at absPath
// (the filesystem module's signed /api/file/ route). Backs the MCP
// embed_file tool.
func (s *Server) FileURL(ctx context.Context, absPath string) (string, error) {
	return s.filesystemModule().FileURL(ctx, absPath)
}

// requestFence tracks every admitted HTTP request. Shutdown may force a stuck
// connection closed, but a handler can keep running detached work (a
// confirmed plugin action writes its receipt under WithoutCancel); close
// stops admission and waits for those handlers before their dependencies are
// torn down.
type requestFence struct {
	mu      sync.Mutex
	stopped bool
	wg      sync.WaitGroup
}

func (f *requestFence) track(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		if f.stopped {
			f.mu.Unlock()
			http.Error(w, "server is shutting down", http.StatusServiceUnavailable)
			return
		}
		f.wg.Add(1)
		f.mu.Unlock()
		defer f.wg.Done()
		next.ServeHTTP(w, r)
	})
}

// close refuses new requests and waits for admitted ones.
func (f *requestFence) close() {
	f.mu.Lock()
	f.stopped = true
	f.mu.Unlock()
	f.wg.Wait()
}

// broadcastGitCommand sends identity and a refresh hint, never shell arguments
// or output. A failed command may still have changed the repository.
func (s *Server) broadcastGitCommand(ctx context.Context, platformID, sessionID, action string) {
	if sessionID == "" || (action != "push" && action != "commit") {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var session *db.Session
	if adapter, ok := s.metadataAdapter(ctx, platformID, sessionID); ok {
		// Hints must never trigger transcript reads or RPCs in the stream.
		if cached, ok := adapter.(interface {
			CachedSession(string) (db.Session, bool)
		}); ok {
			if row, found := cached.CachedSession(sessionID); found {
				session = &row
			}
		}
	}
	if session == nil {
		return
	}
	owner := session.RemoteID
	if owner == "" {
		owner = "local"
	}
	payload, _ := json.Marshal(map[string]string{
		"sessionID": sessionID, "action": action, "remoteId": owner,
		"projectId": session.ProjectID, "directory": session.Directory,
	})
	s.broadcastGlobalEvent("ocman.git.command", payload)
}

const archiveResurfaceKey = "session.archive_resurface"

func (s *Server) archiveResurfaceMode(ctx context.Context) (string, error) {
	value, _, err := s.stateDB.GetSetting(ctx, archiveResurfaceKey)
	if value != "activity" {
		value = "halt"
	}
	return value, err
}

type archiveResurfaceBody struct {
	Mode string `json:"mode"`
}

func (s *Server) archiveResurfaceSetting() httpx.SettingRoute[archiveResurfaceBody] {
	return httpx.SettingRoute[archiveResurfaceBody]{
		Name:      "archive resurfacing setting",
		Available: s.hasStateDB,
		Get: func(ctx context.Context) (any, error) {
			mode, err := s.archiveResurfaceMode(ctx)
			return archiveResurfaceBody{mode}, err
		},
		Validate: func(body *archiveResurfaceBody) error {
			if body.Mode != "activity" && body.Mode != "halt" {
				return errors.New("mode must be activity or halt")
			}
			return nil
		},
		Set: func(ctx context.Context, body archiveResurfaceBody) error {
			return s.stateDB.SetSetting(ctx, archiveResurfaceKey, body.Mode)
		},
	}
}

func (s *Server) hasStateDB() bool { return s.stateDB != nil }

// discoverForgeClients reads this machine's forge credentials when a Server
// is built. Tests replace it so they never read the developer's gh token or
// tea logins. projectforge reaches the clients through
// resolveForge; the previews module sees only their credentials.
var discoverForgeClients = sourcecontrol.DiscoverClients

// resolveForge returns the hub's client for a classified remote, or false
// when its type is unsupported or its host has no configured client.
func (s *Server) resolveForge(rem forge.Remote) (forge.Forge, bool) {
	// GitHub operations always target the canonical API, never a caller-supplied host.
	if rem.Type == forge.RemoteTypeGitHub {
		rem.Host = "github.com"
	}
	ctx, cancel := s.lifetimeCall()
	defer cancel()
	return s.sourceControlModule().Resolve(ctx, rem)
}

// knowsForgejo reports whether the hub has a Forgejo client for host; it
// classifies an owner's remotes.
func (s *Server) knowsForgejo(host string) bool {
	return s.sourceControlModule().Knows(host)
}

// RefusedHeader marks a message that was definitely not sent or queued.
const RefusedHeader = "X-Ocman-Refused"

// queuedSendReason says what the queue shows about a failed send. Like a direct
// send it only passes on text worded for the user.
func queuedSendReason(err error) string {
	var invalid *sessionsvc.ValidationError
	var refusal *asides.Refusal
	var busy *platforms.BusyError
	switch {
	case errors.As(err, &invalid):
		return invalid.Error()
	case errors.As(err, &refusal):
		return refusal.Message
	case errors.Is(err, queuesvc.ErrEmptyMessage), errors.Is(err, queuesvc.ErrModelPlatform), errors.Is(err, sessionsvc.ErrNoPlatformAvailable):
		return err.Error()
	case errors.As(err, &busy):
		return busy.Message
	case errors.Is(err, platforms.ErrMessageTooLarge):
		return platforms.ErrMessageTooLarge.Error()
	case errors.Is(err, platforms.ErrDeliveryUnconfirmed):
		return httpx.UnconfirmedDelivery
	case errors.Is(err, platforms.ErrPlatformUnreachable), errors.Is(err, platforms.ErrRemoteOffline):
		return "The agent could not be reached."
	}
	return ""
}

// writeSessionSvcError maps a sessionsvc error to an HTTP response.
func writeSessionSvcError(w http.ResponseWriter, msg string, err error) {
	var ve *sessionsvc.ValidationError
	if errors.As(err, &ve) {
		http.Error(w, ve.Error(), http.StatusBadRequest)
		return
	}
	var refusal *asides.Refusal
	if errors.As(err, &refusal) {
		w.Header().Set(RefusedHeader, "1") // nothing was accepted, so the client can say why
		http.Error(w, refusal.Message, refusal.Status)
		return
	}
	if errors.Is(err, queuesvc.ErrEmptyMessage) || errors.Is(err, queuesvc.ErrModelPlatform) {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if errors.Is(err, sessionsvc.ErrNoPlatformAvailable) {
		httpx.Unavailable(w, err, err.Error())
		return
	}
	if errors.Is(err, platforms.ErrMessageTooLarge) {
		w.Header().Set(RefusedHeader, "1")
	}
	httpx.WritePlatformError(w, msg, err)
}

// Session consumers start only after identity cutover. Kept together so prompt
// watchers, archive jobs and feature workers cannot accidentally bypass
// the preparation fence even though the HTTP application is already serving.
func (s *Server) startSessionServices(ctx context.Context, workers *sync.WaitGroup) error {
	if err := s.repairModelConfigurations(ctx); err != nil && ctx.Err() == nil {
		return err
	}
	if err := s.startModules(ctx, workers); err != nil {
		return err
	}
	s.watchProviderPrompts(ctx, workers)
	if s.hasStoredHistory() {
		workers.Go(func() { s.runSessionSearchBackfill(ctx) })
	}
	workers.Go(func() { s.runProjectsIndexLoop(ctx) })
	if _, enabled := s.registry.Get(opencode.PlatformID); enabled {
		if health, ok := s.router().Local().(interface{ RunOpenCodeHealthChecks(context.Context) }); ok {
			workers.Go(func() { health.RunOpenCodeHealthChecks(ctx) })
		}
		workers.Go(func() { ocv2.WatchInstalledVersion(ctx) })
		if sup, ok := s.router().Local().(interface{ RunMachineSupervisor(context.Context) }); ok {
			workers.Go(func() { sup.RunMachineSupervisor(ctx) })
		}
	}
	return nil
}
