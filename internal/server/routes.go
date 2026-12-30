package server

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"net/http"
	"regexp"
	"strings"

	log "github.com/sirupsen/logrus"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"github.com/ocman/ocman/internal/httpx"
	"github.com/ocman/ocman/internal/webui"
)

// routes builds the full HTTP route table: API endpoints plus static
// file serving with SPA fallback. Extracted from StartOnListener so
// the route table is pure data and independently testable.
//
// API routes use method patterns ("GET /api/projects"), so the mux
// answers a wrong method with 405 and an Allow header. They live on their
// own mux: the SPA fallback matches every path, and sharing a mux with it
// would turn a GET to a POST-only route into the SPA's 404.
func (s *Server) routes() (*http.ServeMux, error) {
	api := http.NewServeMux()

	// Routes that are localhost-only (tmux, debug log, hooks) use the
	// localhost guard, which also validates browser origin.
	auth := s.requireAuth
	setting := func(pattern string, h http.HandlerFunc) { api.HandleFunc(pattern, s.settingsHandler(auth(h))) }
	api.HandleFunc("GET /api/system/stats", auth(s.handleSystemStats))
	api.HandleFunc("GET /api/session-identity", auth(s.handleSessionIdentity))
	api.HandleFunc("GET /api/sessions", auth(s.handleSessions))
	api.HandleFunc("POST /api/sessions", auth(s.handleCreateSession))
	api.HandleFunc("POST /api/sessions/search", auth(s.handleSessionContentSearch))
	api.HandleFunc("GET /api/sessions/notify", auth(s.handleSessionsNotify))
	api.HandleFunc("GET /api/events", auth(s.handleGlobalEvents))
	api.HandleFunc("POST /api/client-activity", auth(s.handleClientActivity))
	s.mountSessionRoutes(api)
	api.HandleFunc("GET /api/capabilities", auth(s.handleCapabilities))
	api.HandleFunc("GET /api/doctor", auth(s.handleDoctor))
	api.HandleFunc("GET /api/provider-accounts", s.requireLocalhost(s.handleProviderAccounts))
	api.HandleFunc("GET /api/hook-plugin", s.requireLocalhost(s.handleHookPlugin))
	api.HandleFunc("POST /api/hook-plugin/install", s.requireLocalhost(s.handleHookPlugin))
	api.HandleFunc("POST /api/hook-plugin/uninstall", s.requireLocalhost(s.handleHookPlugin))
	// Git and worktree endpoints belong to the git module.

	// PR/Issue sidebar endpoints (upstreams, lists, checks, handle) and the
	// prompt templates belong to the project forge module.
	s.mountModules(api)

	// Registration of ocman in OpenCode's global config. The install
	// route writes a file in the user's home directory, so it's
	// localhost-only like the other host-control routes.
	api.HandleFunc("GET /api/mcp/config", auth(s.handleMCPConfigStatus))
	api.HandleFunc("POST /api/mcp/config/install", s.requireLocalhost(s.handleMCPConfigInstall))

	// Auth endpoints. /me is unauthenticated by design (the SPA needs
	// to learn its auth state before it can show the lockscreen).
	// /login and /logout are also unauthenticated — /login is where
	// you prove yourself; /logout just clears a cookie and is
	// idempotent for an already-anonymous client.
	api.HandleFunc("GET /api/auth/me", s.handleAuthMe)
	api.HandleFunc("POST /api/auth/login", s.csrfGuard(s.handleAuthLogin))
	api.HandleFunc("POST /api/auth/logout", s.csrfGuard(s.handleAuthLogout))

	// Settings endpoints — user preferences that must be shared with the
	// backend. The judge settings belong to the auto-approve module.
	s.defaultAgentSetting().Mount(setting, "/api/settings/default-agent")
	// Toggle for worktree sessions inheriting the parent's always-allow
	// permissions at split time (issue #101; on by default).
	s.archiveResurfaceSetting().Mount(setting, "/api/settings/archive-resurface")
	// New-session machine picker resolver (multi-remote support).
	api.HandleFunc("POST /api/sessions/resolve-targets", auth(s.handleResolveTargets))

	// Best-effort remote-logging sink for the frontend. Network clients need
	// a login even where other routes are open, so anonymous ones can't flood
	// the log. See handleDebugLog for the JSON shape.
	api.HandleFunc("POST /api/debug/log", s.requireLocalOrLogin(s.handleDebugLog))

	mux := http.NewServeMux()
	mux.Handle("/api/", withLogRoute(api, s.invalidateSessionWrites(api)))

	// MCP server — localhost-only, enabled by default.
	// Password auth applies here like everywhere else. Clients that
	// can't send a cookie use the dedicated loopback listener instead
	// (-mcp-addr, see startMCPListener).
	mcpHandler := s.requireLocalhost(s.mcpHandler().ServeHTTP)
	mux.HandleFunc("/mcp", mcpHandler)
	mux.HandleFunc("/mcp/", mcpHandler)

	// Static files with SPA fallback
	staticContent, err := webui.FS()
	if err != nil {
		return nil, fmt.Errorf("failed to get static subtree: %w", err)
	}
	mux.Handle("/", staticHandler(staticContent))
	return mux, nil
}

// withLogRoute records the matched route for diagnostics. The timing middleware
// cannot read it from its own request, because otelhttp serves a copy.
func withLogRoute(mux *http.ServeMux, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, route := mux.Handler(r)
		httpx.AddLogFields(w, log.Fields{"route": route, "path": r.URL.Path})
		// Inside otelhttp, so later log lines and the trace name each other.
		httpx.SetLogContext(w, r.Context())
		trace.SpanFromContext(r.Context()).SetAttributes(attribute.String("ocman.request_id", httpx.RequestID(r.Context())))
		next.ServeHTTP(w, r)
	})
}

// Vite content-addressed output only; plugin-shared URLs are deliberately stable.
var hashedAssetPath = regexp.MustCompile(`^/assets/[^/]+-[A-Za-z0-9_-]{8,}\.(js|css|woff2?|ttf|svg|png|jpe?g|gif|webp|ico|avif)$`)

func staticHandler(staticContent fs.FS) http.Handler {
	fileServer := http.FileServer(http.FS(staticContent))
	etags := buildStaticETags(staticContent)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-cache")
		path := r.URL.Path
		target := "index.html"
		spaFallback := true
		if path == "/" {
			spaFallback = false
		} else if rel := strings.TrimPrefix(path, "/"); rel != "" {
			if _, ok := etags[rel]; ok {
				target = rel
				spaFallback = false
				if hashedAssetPath.MatchString(path) {
					w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
				}
			}
		}
		if etag, ok := etags[target]; ok {
			w.Header().Set("ETag", etag)
			if (r.Method == http.MethodGet || r.Method == http.MethodHead) &&
				r.Header.Get("Range") == "" &&
				etagMatches(r.Header.Get("If-None-Match"), etag) {
				w.WriteHeader(http.StatusNotModified)
				return
			}
		}
		if spaFallback {
			// SPA fallback: serve index.html for client-side routes
			r.URL.Path = "/"
		}
		fileServer.ServeHTTP(w, r)
	})
}

func buildStaticETags(staticContent fs.FS) map[string]string {
	etags := make(map[string]string)
	_ = fs.WalkDir(staticContent, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		data, readErr := fs.ReadFile(staticContent, path)
		if readErr != nil {
			return nil
		}
		sum := sha256.Sum256(data)
		etags[path] = `"` + hex.EncodeToString(sum[:8]) + `"`
		return nil
	})
	return etags
}

func etagMatches(header, target string) bool {
	if header == "" || target == "" {
		return false
	}
	target = strings.TrimPrefix(target, "W/")
	for part := range strings.SplitSeq(header, ",") {
		cand := strings.TrimSpace(part)
		if cand == "*" || strings.TrimPrefix(cand, "W/") == target {
			return true
		}
	}
	return false
}
