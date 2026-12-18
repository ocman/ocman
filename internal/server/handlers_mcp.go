package server

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strings"
	"time"

	log "github.com/sirupsen/logrus"

	mcplib "github.com/mark3labs/mcp-go/mcp"
	mcpserver "github.com/mark3labs/mcp-go/server"
	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/httpx"
	internalmcp "github.com/ocman/ocman/internal/mcp"
	"github.com/ocman/ocman/internal/mcpauth"
	"github.com/ocman/ocman/internal/module"
	"github.com/ocman/ocman/internal/opencodeconfig"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/statev2"
)

// handleMCPConfigStatus reports whether OpenCode's global config
// registers ocman's MCP endpoint, so the UI can offer to install it.
// Never fails the request on a config problem: an unreadable or
// hand-commented config is a status to display, not an error.
func (s *Server) handleMCPConfigStatus(w http.ResponseWriter, _ *http.Request) {
	if reason := s.mcpUnavailableReason(); reason != "" {
		httpx.WriteJSON(w, map[string]interface{}{
			"configured":  false,
			"editable":    false,
			"unavailable": true,
			"reason":      reason,
			"wantUrl":     "",
		})
		return
	}
	st, err := opencodeconfig.Check(s.mcpServerURL(), s.mcpClientTokenFile())
	if err != nil {
		log.WithError(err).Debug("mcp: cannot resolve opencode config path")
		httpx.WriteJSON(w, map[string]interface{}{
			"configured": false,
			"editable":   false,
			"reason":     err.Error(),
			"wantUrl":    s.mcpServerURL(),
		})
		return
	}
	httpx.WriteJSON(w, st)
}

// handleMCPConfigInstall writes the ocman MCP entry into OpenCode's
// global config, backing up the original first. Localhost-only: it
// modifies a file in the user's home directory.
func (s *Server) handleMCPConfigInstall(w http.ResponseWriter, _ *http.Request) {
	if reason := s.mcpUnavailableReason(); reason != "" {
		http.Error(w, reason, http.StatusConflict)
		return
	}
	url := s.mcpServerURL()
	backup, err := opencodeconfig.Install(url, s.mcpClientTokenFile())
	if err != nil {
		log.WithError(err).Warn("mcp: installing opencode config failed")
		status := http.StatusInternalServerError
		if errors.Is(err, opencodeconfig.ErrNotEditable) {
			// The config is the user's to fix; not a server fault.
			status = http.StatusConflict
		}
		http.Error(w, err.Error(), status)
		return
	}
	st, err := opencodeconfig.Check(url, s.mcpClientTokenFile())
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	log.WithFields(log.Fields{"path": st.Path, "backup": backup, "url": url}).
		Info("mcp: registered ocman in the OpenCode config")
	httpx.WriteJSON(w, map[string]interface{}{
		"installed":  st.Configured,
		"path":       st.Path,
		"backupPath": backup,
		"url":        url,
	})
}

// ensureOpenCodeMCPLayout runs at startup so an installed ocman entry keeps
// working: a flat mcp.ocman entry written by older ocman moves to the
// mcp.servers layout (OpenCode drops codemode from flat entries and would
// hide ocman's tools behind Code Mode), and an entry installed before the listener required a bearer
// token gains the token-file reference. url and tokenFile are the MCP
// listener's finalized URL and client token file (see StartOnListener).
func ensureOpenCodeMCPLayout(url, tokenFile, webURL string) {
	backup, err := opencodeconfig.RepairLocalEntry(url, tokenFile, webURL)
	switch {
	case errors.Is(err, opencodeconfig.ErrNotEditable):
		log.WithError(err).Info("mcp: cannot update ocman's OpenCode MCP entry; set codemode to false and the Authorization header by hand (see the MCP docs)")
	case err != nil:
		log.WithError(err).Warn("mcp: updating ocman's OpenCode MCP entry failed")
	case backup != "":
		log.WithField("backup", backup).Info("mcp: updated ocman's OpenCode MCP entry (v2 layout, Code Mode off, bearer token)")
	}
}

// WithMCPTokenFile sets where the dedicated MCP listener's bearer token is
// published for same-user clients. Must be called before Start.
func (s *Server) WithMCPTokenFile(path string) *Server {
	s.mcpTokenFile = path
	return s
}

// mcpClientTokenFile is the token file clients of mcpServerURL must send,
// or "" when that URL is the main port (where normal auth applies instead)
// or no file is published.
func (s *Server) mcpClientTokenFile() string {
	if s.mcpAddr == "" {
		return ""
	}
	return s.mcpTokenFile
}

// requireMCPToken admits only requests bearing the install's MCP token.
func (s *Server) requireMCPToken(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !mcpauth.Authorized(r, s.mcpToken) {
			w.Header().Set("WWW-Authenticate", `Bearer realm="ocman"`)
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		h(w, r)
	}
}

// mcpHandler returns the MCP handler shared by both mounts. Only agents
// speak MCP (the browser uses REST), so user-only Factory actions are
// refused here as well as on the dedicated listener.
func (s *Server) mcpHandler() http.Handler {
	s.mcpHandlerOnce.Do(func() { s.mcpHandlerCached = s.buildMCPHandler() })
	return s.mcpHandlerCached
}

// buildMCPHandler constructs the MCP server handler from the Server's
// existing dependencies and returns it as an http.Handler.
//
// The handler is localhost-only (enforced by the caller in StartOnListener).
// It is only registered when the OpenCode platform adapter is present.
func (s *Server) buildMCPHandler() http.Handler {
	return s.buildMCPHandlerFor(sessionMCPService{s})
}

func (s *Server) buildMCPHandlerFor(sessionService sessionMCPService) http.Handler {
	deps := internalmcp.Deps{
		SignFile:       s.FileURL,
		SessionService: sessionService,
		SessionOwnerID: s.historyOwner,
		ToolMiddleware: internalmcp.SessionReferenceMiddleware(func(ctx context.Context, kind, native string) (string, error) {
			if s.sessions == nil {
				return "", platforms.ErrHistoryUnavailable
			}
			row, err := s.sessions.LookupLocalCaller(ctx, kind, native)
			if err != nil {
				if !internalmcp.CallerPending(err) {
					log.WithContext(ctx).WithError(err).WithFields(log.Fields{"caller_platform": kind, "caller_session": native}).Warn("MCP caller could not be resolved to an Ocman session")
				}
				return "", err
			}
			return row.ID, nil
		}),
	}
	if s.sessions != nil {
		deps.ModelCatalog = s.sessions.DirectoryCatalog
	}
	var filters []module.ToolFilter
	var dynamic []module.DynamicToolProvider
	for _, m := range s.modules() {
		if p, ok := m.(module.ToolProvider); ok {
			deps.Tools = append(deps.Tools, p.Tools()...)
		}
		if f, ok := m.(module.ToolFilter); ok {
			filters = append(filters, f)
		}
		if p, ok := m.(module.DynamicToolProvider); ok {
			dynamic = append(dynamic, p)
		}
	}
	deps.ToolFilter = moduleToolFilter(filters)
	if len(dynamic) > 0 {
		var builtin []string
		for _, t := range internalmcp.ServerTools(deps) {
			builtin = append(builtin, t.Tool.Name)
		}
		for _, p := range dynamic {
			p.SetBuiltinTools(builtin)
		}
		deps.DynamicTools = func(ctx context.Context) []mcpserver.ServerTool {
			var tools []mcpserver.ServerTool
			for _, p := range dynamic {
				tools = append(tools, p.DynamicTools(ctx)...)
			}
			return tools
		}
	}
	return internalmcp.New(deps).Handler()
}

// moduleToolFilter applies every module's filter at request time, so the
// shared MCP handler follows setting changes without a restart.
func moduleToolFilter(filters []module.ToolFilter) func(context.Context, []mcplib.Tool) []mcplib.Tool {
	return func(ctx context.Context, tools []mcplib.Tool) []mcplib.Tool {
		for _, f := range filters {
			tools = f.FilterTools(ctx, tools)
		}
		return tools
	}
}

type sessionMCPService struct{ server *Server }

func (s sessionMCPService) ListSessions(ctx context.Context, directory string) ([]db.Session, error) {
	// MCP applies its response limit after matching, so retain the full catalogue.
	sessions, err := s.server.handoffModule().Project(ctx, s.server.fanOutSessions(ctx, directory, 0, s.server.registry.RememberSessions))
	if err != nil {
		return nil, err
	}
	sessions = sortAndLimitSessions(sessions, -1)
	if s.server.stateDB != nil {
		if err := s.server.applySessionStateReadOnly(ctx, sessions); err != nil {
			return nil, err
		}
	}
	if err := s.server.applyCatalogueOrigins(ctx, sessions); err != nil {
		return nil, err
	}
	applySessionNotice(sessions)
	return sessions, nil
}

// SearchSessionText searches this owner's retained platform-independent history;
// it never opens native databases or searches remote owners.
func (s sessionMCPService) SearchSessionText(ctx context.Context, query, directory string, since int64, within []db.Session) ([]db.TextMatch, error) {
	if !s.server.hasStoredHistory() {
		return nil, platforms.ErrHistoryUnavailable
	}
	// Non-nil even when empty, so no eligible session means no matches.
	refs := make([]statev2.SessionRef, 0, len(within))
	for _, session := range within {
		refs = append(refs, statev2.SessionRef{Platform: session.Platform, SessionID: session.ID})
	}
	stored, err := s.server.historyAnalytics.Store.SearchText(ctx, s.server.historyOwner, query, directory, since, 500, refs)
	if err != nil {
		return nil, err
	}
	matches := make([]db.TextMatch, 0, len(stored))
	for _, match := range stored {
		matches = append(matches, db.TextMatch{Platform: match.Platform, SessionID: match.SessionID, PartID: match.PartID, MessageID: match.MessageID, Role: match.Role, Snippet: match.Snippet})
	}
	return matches, nil
}

func (s sessionMCPService) GetSession(ctx context.Context, platform, id string, messageLimit int) (*platforms.SessionDetail, error) {
	segment, platform, id, lookupErr := s.readBinding(ctx, platform, id)
	if lookupErr != nil {
		return nil, lookupErr
	}
	if strings.HasPrefix(id, "ocm_") || s.server.sessions.CanonicalSessionReferences(platform) {
		info, err := s.server.sessions.LookupSessionReference(ctx, platform, id)
		if err != nil {
			return nil, err
		}
		platform, id = s.identityPlatform(ctx, info), s.server.sessions.CoreSessionReference(info)
	}
	var adapter platforms.Platform
	var detail *platforms.SessionDetail
	var err error
	if platform == "" {
		adapter, detail, err = s.findSession(ctx, id, messageLimit)
	} else if a, ok := s.server.registry.Get(platforms.ID(platform)); ok {
		adapter = a
		detail, err = a.Session(ctx, id, messageLimit, 0)
	} else {
		return nil, platforms.ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if detail == nil || detail.Session == nil {
		return nil, platforms.ErrNotFound
	}
	if s.server.stateDB != nil {
		sessions := []db.Session{*detail.Session}
		if err := s.server.applySessionStateReadOnly(ctx, sessions); err != nil {
			return nil, err
		}
		detail.Session = &sessions[0]
	}
	s.enrichDetail(ctx, adapter, id, detail)
	if segment.Root != "" {
		if err := s.server.handoffModule().Merge(ctx, segment, detail, messageLimit, 0, -1); err != nil {
			return nil, err
		}
	} else if err := s.server.handoffModule().ProjectDetail(ctx, detail); err != nil {
		return nil, err
	}
	return detail, nil
}

// findSession asks every available adapter for id, so callers may omit the
// platform. Session IDs are only unique per platform, so more than one hit
// is ambiguous rather than a guess.
// ponytail: sequential fan-out, one Session call per adapter (remotes are a
// gRPC round trip each); go concurrent if many remotes make this slow.
func (s sessionMCPService) findSession(ctx context.Context, id string, messageLimit int) (platforms.Platform, *platforms.SessionDetail, error) {
	var found platforms.Platform
	var detail *platforms.SessionDetail
	var matches []string
	var firstErr error
	for _, p := range s.server.registry.Platforms() {
		if !p.Available(ctx) {
			continue
		}
		d, err := p.Session(ctx, id, messageLimit, 0)
		if err != nil {
			if !errors.Is(err, platforms.ErrNotFound) && firstErr == nil {
				firstErr = err
			}
			continue
		}
		if d == nil || d.Session == nil {
			continue
		}
		found, detail = p, d
		matches = append(matches, string(p.ID()))
	}
	switch {
	case len(matches) > 1:
		return nil, nil, internalmcp.AmbiguousSessionError{Platforms: matches}
	case len(matches) == 1:
		return found, detail, nil
	case firstErr != nil:
		return nil, nil, firstErr
	}
	return nil, nil, platforms.ErrNotFound
}

// mcpServerURL returns the absolute URL of the MCP server endpoint.
// The dedicated loopback listener wins when configured — it's the one
// address that works regardless of password auth. Used in
// /api/capabilities.
func (s *Server) mcpServerURL() string {
	addr := s.mcpAddr
	if addr == "" {
		addr = s.addr
	}
	if addr == "" {
		addr = "localhost:8229"
	}
	// If the address is just a port (":8229"), prepend localhost.
	if len(addr) > 0 && addr[0] == ':' {
		addr = "localhost" + addr
	}
	return fmt.Sprintf("http://%s/mcp", addr)
}

// mcpUnavailableReason explains why there is no stable MCP URL to offer,
// or returns "". That is the case only when the dedicated listener is
// down and the main port is ephemeral (the desktop app's 127.0.0.1:0):
// the fallback URL would be dead after the next launch. A fixed main
// port (CLI mode, or a pinned -gui-addr) stays a valid fallback.
func (s *Server) mcpUnavailableReason() string {
	if !s.openCodeEnabled() {
		return "OpenCode is not enabled on this machine"
	}
	if s.mcpAddr != "" {
		return ""
	}
	if _, port, err := net.SplitHostPort(s.addr); err != nil || port != "0" {
		return ""
	}
	if s.mcpListenErr != "" {
		return "the dedicated MCP listener is unavailable (" + s.mcpListenErr + "); free the -mcp-addr port and restart ocman"
	}
	return "the dedicated MCP listener is disabled (-mcp-addr is empty); set -mcp-addr and restart ocman"
}

// WithMCPAddr configures the dedicated MCP listener address. Must be
// called before Start. Empty disables the dedicated listener.
func (s *Server) WithMCPAddr(addr string) *Server {
	s.mcpAddr = addr
	return s
}

// startMCPListener serves /mcp on its own loopback-bound listener and
// returns a shutdown func (never nil).
//
// Why a second port: native MCP clients cannot present an auth cookie,
// so this endpoint accepts a per-install bearer token (mcpauth) instead,
// and only from a loopback peer. On the main port that would be unsafe —
// a reverse proxy fronting ocman makes every forwarded request look
// loopback. A separate loopback-bound listener is unreachable through that
// proxy by construction.
//
// Any problem (non-loopback address, port in use, no token) is logged and the
// dedicated listener is skipped: /mcp stays available on the main port
// under the normal auth rules, so this fails closed, never open.
func (s *Server) startMCPListener() func() {
	// An empty result releases waiting supervisors on disabled or failed binds.
	defer func() {
		for _, p := range s.registryPlatforms() {
			if sink, ok := p.(interface{ SetMCPAddr(string) }); ok {
				sink.SetMCPAddr(s.mcpAddr)
			}
		}
	}()
	noop := func() {}
	if s.mcpAddr == "" {
		return noop
	}
	host, _, err := net.SplitHostPort(s.mcpAddr)
	if err != nil {
		log.WithError(err).WithField("addr", s.mcpAddr).Warn("mcp: invalid -mcp-addr, dedicated MCP listener disabled")
		s.mcpListenErr = fmt.Sprintf("%s: %v", s.mcpAddr, err)
		s.mcpAddr = ""
		return noop
	}
	if !isLoopbackHostname(strings.Trim(host, "[]")) {
		log.WithField("addr", s.mcpAddr).Warn("mcp: -mcp-addr must be a loopback address (any local user can connect); dedicated MCP listener disabled")
		s.mcpListenErr = "-mcp-addr " + s.mcpAddr + " is not a loopback address"
		s.mcpAddr = ""
		return noop
	}
	// Every local UID can reach a loopback port, so the listener also
	// requires the install's bearer token. Without one it stays off.
	var store mcpauth.SecretStore
	if s.stateDB != nil {
		store = s.stateDB
	}
	token, err := mcpauth.Ensure(s.lifetime(), store, s.mcpTokenFile)
	if err != nil {
		log.WithError(err).Warn("mcp: cannot load the MCP bearer token, dedicated MCP listener disabled")
		s.mcpListenErr = "MCP bearer token unavailable: " + err.Error()
		s.mcpAddr = ""
		return noop
	}
	s.mcpToken = token
	ln, err := net.Listen("tcp", s.mcpAddr)
	if err != nil {
		log.WithError(err).WithField("addr", s.mcpAddr).Warn("mcp: cannot bind -mcp-addr, dedicated MCP listener disabled")
		s.mcpListenErr = fmt.Sprintf("%s: %v", s.mcpAddr, err)
		s.mcpAddr = ""
		return noop
	}

	// Resolve the bound address so a ":0" request reports the real port
	// through mcpServerURL / the boot log.
	s.mcpAddr = ln.Addr().String()

	mux := http.NewServeMux()
	// requireLoopbackPeer is belt-and-braces: the listener is already
	// loopback-bound, but it also rejects cross-origin browser requests.
	// requireMCPToken is the credential. Agent sessions use this endpoint.
	// Operator decisions remain user-only; mutable Factory Issues can be
	// maintained from any agent session.
	h := s.requireLoopbackPeer(s.requireMCPToken(s.mcpHandler().ServeHTTP))
	mux.HandleFunc("/mcp", h)
	mux.HandleFunc("/mcp/", h)
	mux.HandleFunc("POST /hook", s.requireLoopbackPeer(s.requireMCPToken(s.handleHook)))
	srv := newHTTPServer(ln.Addr().String(), s.requests.track(withSecurityHeaders(s.withMCPReadiness(mux))))
	listenerCtx, stopRequests := context.WithCancel(s.lifetime())
	srv.BaseContext = func(net.Listener) context.Context { return listenerCtx }
	done := make(chan struct{})

	go func() {
		defer close(done)
		log.WithField("addr", ln.Addr().String()).Info("mcp server started")
		if err := srv.Serve(ln); err != nil && err != http.ErrServerClosed {
			log.WithError(err).Warn("mcp: dedicated listener stopped")
		}
	}()
	return func() {
		stopRequests()
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if err := srv.Shutdown(ctx); err != nil {
			_ = srv.Close()
		}
		_ = ln.Close() // Shutdown can run before Serve has registered the listener.
		<-done
	}
}

func (s *Server) registryPlatforms() []platforms.Platform {
	if s.registry == nil {
		return nil
	}
	return s.registry.Platforms()
}
