package server

import (
	"errors"
	"net/http"
	"strings"

	log "github.com/sirupsen/logrus"

	"github.com/ocman/ocman/internal/httpx"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/platforms/identity"
	"github.com/ocman/ocman/internal/sessioncatalog"
	"github.com/ocman/ocman/internal/sessionhandoff"
	"github.com/ocman/ocman/internal/sessionsvc"
)

func writeIdentityError(w http.ResponseWriter, err error) {
	var invalid *sessionsvc.ValidationError
	switch {
	case errors.As(err, &invalid):
		http.Error(w, err.Error(), http.StatusBadRequest)
	case errors.Is(err, sessioncatalog.ErrCreating), errors.Is(err, sessioncatalog.ErrCreationFailed), errors.Is(err, sessioncatalog.ErrBindingConflict):
		http.Error(w, err.Error(), http.StatusConflict)
	default:
		httpx.WritePlatformError(w, "resolving session identity", err)
	}
}

func (s *Server) handleSessionIdentity(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	scope := q.Get("platform")
	if linkScope := q.Get("ownerPlatform"); linkScope != "" {
		owner, key := platforms.SplitPlatformID(linkScope)
		if owner == "" || key == "" || q.Get("id") == "" || scope != "" {
			http.Error(w, "invalid session link scope", http.StatusBadRequest)
			return
		}
		scope = linkScope
		if owner == s.historyOwner {
			scope = key
		}
		if _, ok := s.registry.Get(platforms.ID(scope)); !ok {
			writeIdentityError(w, platforms.ErrPlatformUnreachable)
			return
		}
	}
	httpx.AddLogFields(w, log.Fields{"session_id": q.Get("id"), "native_session_id": q.Get("nativeId"), "platform": scope})
	info, err := s.sessions.LookupSessionIdentity(r.Context(), scope, platforms.SessionIdentityRequest{ID: q.Get("id"), NativeID: q.Get("nativeId")})
	if err != nil {
		writeIdentityError(w, err)
		return
	}
	public := *info
	if q.Get("ownerPlatform") != "" {
		public.Platform = scope
	}
	public.SourceKey = ""
	httpx.WriteJSON(w, public)
}

// isAsidePath reports a side question write. It never mutates the session, so
// it must neither wait for nor refuse a message, switch or other mutation.
func isAsidePath(r *http.Request) bool {
	_, rest, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/api/session/"), "/")
	return rest == "asides" || strings.HasPrefix(rest, "asides/")
}

// withOwnedSessionPath validates ownership before the core dispatcher and
// more-specific module routes. Canonical adapters retain the Ocman path key;
// handlers read the resolved ID from the route's {id} path value.
func (s *Server) withOwnedSessionPath(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		switch strings.TrimPrefix(r.URL.Path, "/api/session/") {
		case "archive", "seen", "pin":
			id = ""
		}
		if id == "" {
			next(w, r)
			return
		}
		if identity.IsPendingReference(id) {
			s.requireAuth(func(w http.ResponseWriter, _ *http.Request) { writeIdentityError(w, platforms.ErrPlatformUnreachable) })(w, r)
			return
		}
		if !strings.HasPrefix(id, "ocm_") && !s.sessions.CanonicalSessionReferences(r.URL.Query().Get("platform")) {
			next(w, r)
			return
		}
		s.requireAuth(func(w http.ResponseWriter, r *http.Request) {
			platform := r.URL.Query().Get("platform")
			httpx.AddLogFields(w, log.Fields{"session_id": id, "platform": platform})
			if identity.IsSessionID(id) {
				m := s.handoffModule()
				if r.Method != http.MethodGet && !isAsidePath(r) {
					unlock, ok := m.Lock(id)
					if !ok {
						http.Error(w, "Session mutation in progress", http.StatusConflict)
						return
					}
					defer unlock()
				}
				a, err := m.Active(r.Context(), id)
				if err != nil {
					httpx.ServerError(w, "reading platform binding", err)
					return
				}
				if a.Root != "" {
					if err := s.checkConversationOwner(platform, a.Platform); err != nil {
						writeIdentityError(w, err)
						return
					}
					// Reads through a stale execution link serve its conversation, whose
					// public ID tells the browser where to go; writes must name it.
					write := r.Method != http.MethodGet
					if write && (a.Root != id || platform != "" && platform != a.Platform) {
						http.Error(w, "Platform changed. Reopen the conversation.", http.StatusConflict)
						return
					}
					r = r.WithContext(sessionhandoff.WithSegment(r.Context(), a))
					platform = a.Platform
					id = a.Binding
					httpx.AddLogFields(w, log.Fields{"conversation_id": a.Root, "session_id": id, "platform": platform})
				}
			}
			info, err := s.sessions.LookupSessionReference(r.Context(), platform, id)
			if err != nil {
				writeIdentityError(w, err)
				return
			}
			coreID := s.sessions.CoreSessionReference(info)
			if !httpx.ValidID(coreID) {
				http.Error(w, "invalid session binding", http.StatusConflict)
				return
			}
			resolved := r.Clone(r.Context())
			q := resolved.URL.Query()
			// Identity provenance carries the native kind, not a named
			// connection's routing key. Resolve its authenticated physical
			// source before dispatch instead of restoring the native kind.
			route := info.Platform
			_, kind := platforms.SplitPlatformID(info.Platform)
			if _, key, ok := s.registry.PlatformForCanonicalSource(r.Context(), info.OwnerID, kind, info.SourceKey); ok {
				route = string(key)
			}
			q.Set("platform", route)
			httpx.AddLogFields(w, log.Fields{"session_id": coreID, "platform": route})
			resolved.URL.RawQuery = q.Encode()
			resolved.SetPathValue("id", coreID)
			public := info.ID
			if a := sessionhandoff.Current(r.Context()); a.Root != "" {
				public = a.Root
			}
			w.Header().Set("X-Ocman-Session-ID", public)
			next(w, resolved)
		})(w, r)
	}
}
