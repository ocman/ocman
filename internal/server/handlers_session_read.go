package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/ocman/ocman/internal/httpx"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/sessionmodels"
)

// --- Session-scoped read endpoints ---

// listViaAdapter collapses the shared shape of the session-scoped list
// endpoints (agents, commands, questions): resolve the adapter, call
// one list method, nil-guard to an empty JSON array, write the result.
// A free function because Go methods can't have type parameters.
func listViaAdapter[T any](s *Server, w http.ResponseWriter, r *http.Request, errContext string, fetch func(platforms.Platform, context.Context, string) ([]T, error)) {
	s.withSessionAdapter(w, r, func(w http.ResponseWriter, r *http.Request, sessionID string, adapter platforms.Platform) {
		entries, err := fetch(adapter, r.Context(), sessionID)
		if err != nil {
			httpx.WritePlatformError(w, errContext, err)
			return
		}
		if entries == nil {
			entries = []T{}
		}
		httpx.WriteJSON(w, entries)
	})
}

func (s *Server) handleSessionAgents(w http.ResponseWriter, r *http.Request) {
	listViaAdapter(s, w, r, "fetching agent catalog", platforms.Platform.AgentCatalog)
}

func (s *Server) handleSessionCommands(w http.ResponseWriter, r *http.Request) {
	listViaAdapter(s, w, r, "fetching slash commands", platforms.Platform.SlashCommands)
}

func (s *Server) handleSessionModels(w http.ResponseWriter, r *http.Request) {
	s.withSessionAdapter(w, r, func(w http.ResponseWriter, r *http.Request, sessionID string, adapter platforms.Platform) {
		// Answer from the cache; a stale list refreshes in the background and
		// a changed result is announced as ocman.session.models. ?refresh=1
		// (after a reload or restart) reads the platform now.
		fetch := func(ctx context.Context) (*platforms.SessionModelsResponse, error) {
			return adapter.SessionModels(ctx, sessionID)
		}
		read := s.sessionModelsModule().Get
		if r.URL.Query().Get("refresh") == "1" {
			read = s.sessionModelsModule().Refresh
		}
		resp, err := read(r.Context(), string(adapter.ID()), sessionID, fetch)
		if err != nil {
			httpx.WritePlatformError(w, "fetching session models", err)
			return
		}
		if resp == nil {
			resp = &platforms.SessionModelsResponse{Models: []platforms.SessionModel{}}
		}
		if s.sessions != nil {
			for i := range resp.Models {
				if t := s.sessions.SessionCooldownUntil(r.Context(), sessionID, resp.Models[i].Provider); !t.IsZero() {
					resp.Models[i].CooldownUntil = &t
				}
			}
		}
		httpx.WriteJSON(w, resp)
	})
}

// sessionModelsModule caches model picker catalogs per session.
func (s *Server) sessionModelsModule() *sessionmodels.Module {
	return s.sessionModelsMod.get(func() *sessionmodels.Module {
		return sessionmodels.New(sessionmodels.Deps{Changed: s.broadcastSessionModelsChanged})
	})
}

// broadcastSessionModelsChanged tells clients that a session's cached model
// list was replaced by a different one, so open pickers read it again.
// publicSessionEvent renames an execution binding to its conversation.
func (s *Server) broadcastSessionModelsChanged(platform, sessionID string) {
	payload, err := json.Marshal(map[string]string{"platform": platform, "sessionID": sessionID})
	if err == nil {
		s.broadcastGlobalEvent("ocman.session.models", payload)
	}
}

func (s *Server) handleSessionPermissions(w http.ResponseWriter, r *http.Request) {
	s.withSessionAdapter(w, r, func(w http.ResponseWriter, r *http.Request, sessionID string, adapter platforms.Platform) {
		var entries []platforms.LivePrompt
		var err error
		if r.URL.Query().Get("refresh") == "1" {
			// Authoritative read: the observed cache can miss a prompt the
			// session stream delivered, so only this read may prove absence.
			live, ok := adapter.(platforms.PermissionRefresher)
			if !ok {
				http.Error(w, "authoritative permission list unavailable", http.StatusNotImplemented)
				return
			}
			entries, err = live.RefreshPermissions(r.Context(), sessionID)
		} else {
			entries, err = adapter.ListPermissions(r.Context(), sessionID)
		}
		if err != nil {
			httpx.WritePlatformError(w, "listing permissions", err)
			return
		}
		if entries == nil {
			entries = []platforms.LivePrompt{}
		}
		// Kick off auto-approve for any pending permissions resurrected
		// via REST. Without this, prompts that exist before the SSE
		// stream connects (page reload, navigation to a session that
		// already has a pending permission) would never trigger the
		// judge, leaving the UI stuck on the prompt indefinitely.
		// ensureAutoApprove deduplicates against the SSE tee so we
		// don't double-judge a permission that arrives via both paths.
		if !isRemotePlatformID(string(adapter.ID())) {
			s.autoapproveModule().EnsurePending(adapter, sessionID, entries)
		}
		httpx.WriteJSON(w, entries)
	})
}

func (s *Server) handleSessionQuestions(w http.ResponseWriter, r *http.Request) {
	listViaAdapter(s, w, r, "listing questions", platforms.Platform.ListQuestions)
}

// handleSessionChanges aggregates every file-touching tool call in a
// session into a per-file changes summary. Adapters that don't support
// the operation are surfaced as a Supported=false payload
// rather than an HTTP error so the frontend has a single shape to render.
func (s *Server) handleSessionChanges(w http.ResponseWriter, r *http.Request) {
	s.withSessionAdapter(w, r, func(w http.ResponseWriter, r *http.Request, sessionID string, adapter platforms.Platform) {
		changes, err := adapter.SessionChanges(r.Context(), sessionID)
		zero := &platforms.SessionChanges{SessionID: sessionID, Files: []platforms.FileChange{}}
		if changes != nil && changes.Files == nil {
			changes.Files = []platforms.FileChange{}
		}
		writeWithUnsupportedFallback(w, "fetching session changes", changes, err, zero)
	})
}

// writeWithUnsupportedFallback writes the adapter result as JSON. On
// ErrUnsupported (or a nil result) it substitutes `zero` instead, so
// platforms that don't implement the operation return a stable empty
// shape rather than an HTTP error. Any other error goes through
// writePlatformError.
func writeWithUnsupportedFallback[T any](w http.ResponseWriter, desc string, result *T, err error, zero *T) {
	if err != nil {
		if errors.Is(err, platforms.ErrUnsupported) {
			httpx.WriteJSON(w, zero)
			return
		}
		httpx.WritePlatformError(w, desc, err)
		return
	}
	if result == nil {
		httpx.WriteJSON(w, zero)
		return
	}
	httpx.WriteJSON(w, result)
}

// handleSessionInfo returns the per-session info snapshot consumed by
// the right-hand "Session info" panel.
func (s *Server) handleSessionInfo(w http.ResponseWriter, r *http.Request) {
	s.withSessionAdapter(w, r, func(w http.ResponseWriter, r *http.Request, sessionID string, adapter platforms.Platform) {
		info, err := adapter.SessionInfo(r.Context(), sessionID)
		zero := &platforms.SessionInfo{SessionID: sessionID, MCPServers: []platforms.MCPServer{}, LSPServers: []platforms.LSPServer{}, Commits: []platforms.SessionCommit{}}
		if info != nil {
			if info.MCPServers == nil {
				info.MCPServers = []platforms.MCPServer{}
			}
			if info.LSPServers == nil {
				info.LSPServers = []platforms.LSPServer{}
			}
			if s.stateDB != nil && !isRemotePlatformID(string(adapter.ID())) {
				commits, listErr := s.stateDB.ListSessionCommits(r.Context(), string(adapter.ID()), sessionID)
				if listErr != nil {
					httpx.WritePlatformError(w, "fetching session commits", listErr)
					return
				}
				for _, commit := range commits {
					info.Commits = append(info.Commits, platforms.SessionCommit{
						Order: commit.Order, SHA: commit.SHA, Branch: commit.Branch,
						Subject: commit.Subject, SourceMessageID: commit.SourceMessageID,
						ToolPartID: commit.ToolPartID, ToolCallID: commit.ToolCallID,
						ObservedAt: commit.ObservedAt,
					})
				}
				info.CommitCaptureSupported = true
			}
		}
		writeWithUnsupportedFallback(w, "fetching session info", info, err, zero)
	})
}
