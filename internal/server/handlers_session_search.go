package server

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/ocman/ocman/internal/httpx"
	"github.com/ocman/ocman/internal/sessioncatalog"
	"github.com/ocman/ocman/internal/statev2"
)

func (s *Server) handleSessionContentSearch(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	var body struct {
		Query                 string `json:"query"`
		Directory             string `json:"directory"`
		IncludePluginSessions bool   `json:"includePluginSessions"`
		ExcludeArchived       bool   `json:"excludeArchived"`
		ExcludeSnoozed        bool   `json:"excludeSnoozed"`
		ExcludeFactory        bool   `json:"excludeFactory"`
		ExcludeRoutines       bool   `json:"excludeRoutines"`
		ExcludeChildren       bool   `json:"excludeChildren"`
	}
	if !httpx.ReadJSON(w, r, 16<<10, &body) {
		return
	}
	query := strings.TrimSpace(body.Query)
	if query == "" || len(query) > 1024 {
		http.Error(w, "search query must be between 1 and 1024 bytes", http.StatusBadRequest)
		return
	}
	if !s.hasStoredHistory() {
		http.Error(w, "conversation search unavailable", http.StatusServiceUnavailable)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	store := s.historyAnalytics.Store
	ready, err := store.SessionSearchIndexReady(ctx)
	if err != nil {
		httpx.ServerError(w, "read session search index progress", err)
		return
	}
	filter := statev2.SessionTextSearchFilter{Directory: strings.TrimSpace(body.Directory)}
	needCatalogue := !body.IncludePluginSessions || body.ExcludeFactory || body.ExcludeRoutines || body.ExcludeChildren
	if needCatalogue {
		catalogue, err := sessioncatalog.New(s.stateDB)
		if err != nil {
			httpx.ServerError(w, "open session catalogue for search", err)
			return
		}
		if !body.IncludePluginSessions {
			ids, err := catalogue.IDsByOrigin(ctx, s.historyOwner, sessioncatalog.Plugin)
			if err != nil {
				httpx.ServerError(w, "read plugin session IDs for search", err)
				return
			}
			filter.ExcludedIDs = append(filter.ExcludedIDs, ids...)
			bindings, err := s.handoffModule().PluginConversationIDs(ctx)
			if err != nil {
				httpx.ServerError(w, "read plugin conversation bindings for search", err)
				return
			}
			for id := range bindings {
				filter.ExcludedIDs = append(filter.ExcludedIDs, id)
			}
		}
		if body.ExcludeFactory {
			ids, err := catalogue.IDsByOrigin(ctx, s.historyOwner, sessioncatalog.Factory)
			if err != nil {
				httpx.ServerError(w, "read factory session IDs for search", err)
				return
			}
			filter.ExcludedIDs = append(filter.ExcludedIDs, ids...)
		}
		if body.ExcludeRoutines {
			ids, err := catalogue.IDsByOrigin(ctx, s.historyOwner, sessioncatalog.Routine)
			if err != nil {
				httpx.ServerError(w, "read routine session IDs for search", err)
				return
			}
			filter.ExcludedIDs = append(filter.ExcludedIDs, ids...)
		}
		if body.ExcludeChildren {
			ids, err := catalogue.ChildIDs(ctx, s.historyOwner)
			if err != nil {
				httpx.ServerError(w, "read child session IDs for search", err)
				return
			}
			filter.ExcludedIDs = append(filter.ExcludedIDs, ids...)
		}
	}
	if body.ExcludeArchived || body.ExcludeSnoozed {
		snoozed, err := s.stateDB.SnoozedSessions(ctx)
		if err != nil {
			httpx.ServerError(w, "read snoozed sessions for search", err)
			return
		}
		if body.ExcludeSnoozed {
			now := time.Now().UnixMilli()
			for key, until := range snoozed {
				if until > now {
					filter.ExcludedIDs = append(filter.ExcludedIDs, key.SessionID)
				}
			}
		}
		if body.ExcludeArchived {
			archived, err := s.stateDB.ArchivedSessions(ctx)
			if err != nil {
				httpx.ServerError(w, "read archived sessions for search", err)
				return
			}
			if len(archived) > 0 {
				filter.ArchivedAt = make(map[string]int64, len(archived))
				for key, at := range archived {
					if snoozed[key] > 0 {
						continue
					}
					if prev, ok := filter.ArchivedAt[key.SessionID]; !ok || at > prev {
						filter.ArchivedAt[key.SessionID] = at
					}
				}
			}
		}
	}
	matches, err := store.SearchSessionTextFiltered(ctx, s.historyOwner, query, filter)
	if err != nil {
		httpx.ServerError(w, "search session conversation text", err)
		return
	}
	httpx.WriteJSON(w, struct {
		Matches  []statev2.SessionTextMatch `json:"matches"`
		Indexing bool                       `json:"indexing"`
	}{matches, !ready})
}
