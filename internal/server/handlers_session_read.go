package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	log "github.com/sirupsen/logrus"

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
		// A list may be lent between sessions, so it proves nothing about this
		// one. Only the platform can answer for an ID it has not claimed: a
		// missing or wrong session fails there, and a remote session outside
		// the listing gets its models.
		if r.URL.Query().Get("refresh") == "1" || !hasSession(r.Context(), adapter, sessionID) {
			read = s.sessionModelsModule().Refresh
		}
		key := sessionmodels.Key{Platform: string(s.sessionPlatformID(adapter)), SessionID: sessionID}
		if s.stateDB != nil {
			// A list read for the same directory can be borrowed whole. Without
			// a catalogue row, only what holds everywhere is borrowed.
			if row, err := s.canonicalSessionRow(r.Context(), sessionID); err == nil {
				key.Directory = row.Directory
			}
		}
		resp, err := read(r.Context(), key, fetch)
		if err != nil {
			httpx.WritePlatformError(w, "fetching session models", err)
			return
		}
		if resp == nil {
			resp = &platforms.SessionModelsResponse{Models: []platforms.SessionModel{}}
		}
		s.markFavoriteModels(r.Context(), key.Platform, resp.Models)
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

// hasSession reports whether the adapter knows it has the session, without
// asking its platform.
func hasSession(ctx context.Context, adapter platforms.Platform, sessionID string) bool {
	if adapter.Owns(ctx, sessionID) {
		return true
	}
	remote, ok := adapter.(interface {
		ConfirmedSession(context.Context, string) bool
	})
	return ok && remote.ConfirmedSession(ctx, sessionID)
}

// sessionModelsEvent tells clients that a cached model list changed.
const sessionModelsEvent = "ocman.session.models"

// sessionModelsModule caches the model lists pickers show.
func (s *Server) sessionModelsModule() *sessionmodels.Module {
	return s.sessionModelsMod.get(func() *sessionmodels.Module {
		return sessionmodels.New(sessionmodels.Deps{DB: s.stateDB, Changed: s.broadcastSessionModelsChanged})
	})
}

// broadcastSessionModelsChanged tells clients that a session's or a new
// conversation directory's cached model list changed, so open pickers read it
// again. publicSessionEvent renames an execution binding to its conversation.
func (s *Server) broadcastSessionModelsChanged(k sessionmodels.Key) {
	fields := map[string]string{"platform": k.Platform}
	if k.SessionID != "" {
		fields["sessionID"] = k.SessionID
	} else {
		fields["directory"] = k.Directory
	}
	payload, err := json.Marshal(fields)
	if err == nil {
		s.broadcastGlobalEvent(sessionModelsEvent, payload)
	}
}

// readDirectoryModels answers a new conversation's model list from the cache.
func (s *Server) readDirectoryModels(ctx context.Context, platform, directory string, fetch func(context.Context) (*platforms.SessionModelsResponse, error)) (*platforms.SessionModelsResponse, error) {
	resp, err := s.sessionModelsModule().Get(ctx, sessionmodels.Key{Platform: platform, Directory: directory}, fetch)
	if err != nil || resp == nil {
		return resp, err
	}
	s.markFavoriteModels(ctx, platform, resp.Models)
	return resp, nil
}

// storeDirectoryModels is called before a directory's catalog is read. What it
// returns caches the list that read found.
func (s *Server) storeDirectoryModels() func(ctx context.Context, platform, directory string, resp *platforms.SessionModelsResponse) {
	store := s.sessionModelsModule().Begin()
	return func(ctx context.Context, platform, directory string, resp *platforms.SessionModelsResponse) {
		store(ctx, sessionmodels.Key{Platform: platform, Directory: directory}, resp)
		s.markFavoriteModels(ctx, platform, resp.Models)
	}
}

// markFavoriteModels sets the current favorites on a list that can predate
// them. A remote's list also carries the favorites saved on that machine.
func (s *Server) markFavoriteModels(ctx context.Context, platform string, models []platforms.SessionModel) {
	if s.stateDB == nil || len(models) == 0 {
		return
	}
	favorites, err := s.stateDB.ModelFavorites(ctx, s.sessionStatePlatform(platform))
	if err != nil {
		if ctx.Err() == nil {
			log.WithContext(ctx).WithError(err).WithField("platform", platform).Warn("reading model favorites")
		}
		return
	}
	type ref struct{ provider, model string }
	starred := make(map[ref]bool, len(favorites))
	for _, f := range favorites {
		starred[ref{f.Provider, f.Model}] = true
	}
	owner, _ := platforms.SplitPlatformID(platform)
	for i := range models {
		models[i].IsFavorite = starred[ref{models[i].Provider, models[i].Model}] || owner != "" && models[i].IsFavorite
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
