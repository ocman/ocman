package server

import (
	"net/http"
	"strings"

	"github.com/ocman/ocman/internal/httpx"
	"github.com/ocman/ocman/internal/module"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/platforms/identity"
)

// moduleRouter mounts module routes behind the server's guards and applies
// ownership checks before session-scoped handlers inspect paths.
type moduleRouter struct {
	s   *Server
	mux *http.ServeMux
}

func (r moduleRouter) Handle(pattern string, h http.HandlerFunc) {
	r.mux.HandleFunc(pattern, r.sessionPath(pattern, r.s.requireAuth(h)))
}

func (r moduleRouter) Public(pattern string, h http.HandlerFunc) {
	r.mux.HandleFunc(pattern, r.sessionPath(pattern, h))
}

func (r moduleRouter) Local(pattern string, h http.HandlerFunc) {
	guarded := r.s.requireLocalhost(h)
	owned := r.sessionPath(pattern, guarded)
	if pattern == "GET /api/session/{id}/pull-requests" {
		snapshot := r.s.requireLocalhost(func(w http.ResponseWriter, req *http.Request) {
			id, platform := req.PathValue("id"), req.URL.Query().Get("platform")
			if !httpx.ValidID(id) || identity.IsPendingReference(id) ||
				((strings.HasPrefix(id, "ocm_") || r.s.sessions.CanonicalSessionReferences(platform)) && !identity.IsSessionID(id)) {
				http.Error(w, "invalid session reference", http.StatusBadRequest)
				return
			}
			h(w, req)
		})
		r.mux.HandleFunc(pattern, func(w http.ResponseWriter, req *http.Request) {
			q := req.URL.Query()
			owner, _ := platforms.SplitPlatformID(q.Get("platform"))
			if q.Get("sidebar") == "1" && owner != "" {
				// The module matches the exact session ID against the authenticated
				// platform's hub snapshot. There is no live owner fallback.
				snapshot(w, req)
				return
			}
			owned(w, req)
		})
		return
	}
	r.mux.HandleFunc(pattern, owned)
}

func (r moduleRouter) Setting(pattern string, h http.HandlerFunc) {
	r.mux.HandleFunc(pattern, r.sessionPath(pattern, r.s.settingsHandler(r.s.requireAuth(h))))
}

func (r moduleRouter) LocalSetting(pattern string, h http.HandlerFunc) {
	r.mux.HandleFunc(pattern, r.sessionPath(pattern, r.s.settingsHandler(r.s.requireLocalhost(h))))
}

func (r moduleRouter) Guards() module.Guards {
	return module.Guards{Auth: r.s.requireAuth, Localhost: r.s.requireLocalhost}
}

func (r moduleRouter) sessionPath(pattern string, h http.HandlerFunc) http.HandlerFunc {
	// Module commands such as /api/session/snooze take their session ID in
	// the body. Only a declared path parameter is an identity to resolve.
	if strings.Contains(pattern, "/api/session/{") {
		if !strings.Contains(pattern, "/api/session/{id}") {
			panic("session route must name its identity {id}: " + pattern)
		}
		return r.s.withOwnedSessionPath(h)
	}
	return h
}
