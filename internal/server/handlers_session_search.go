package server

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/httpx"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/sessioncatalog"
	"github.com/ocman/ocman/internal/state"
	"github.com/ocman/ocman/internal/statev2"
)

type sessionContentSearchRequest struct {
	Query                 string `json:"query"`
	Directory             string `json:"directory"`
	IncludePluginSessions bool   `json:"includePluginSessions"`
	ExcludeArchived       bool   `json:"excludeArchived"`
	ExcludeSnoozed        bool   `json:"excludeSnoozed"`
	ExcludeFactory        bool   `json:"excludeFactory"`
	ExcludeRoutines       bool   `json:"excludeRoutines"`
	ExcludeChildren       bool   `json:"excludeChildren"`
}

func (r sessionContentSearchRequest) needsPostFilter() bool {
	return strings.TrimSpace(r.Directory) != "" ||
		r.ExcludeArchived || r.ExcludeSnoozed || r.ExcludeFactory || r.ExcludeRoutines || r.ExcludeChildren
}

func (s *Server) handleSessionContentSearch(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	var body sessionContentSearchRequest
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
	var catalogue *sessioncatalog.Store
	var pluginExcluded []string
	if !body.IncludePluginSessions || body.needsPostFilter() {
		catalogue, err = sessioncatalog.New(s.stateDB)
		if err != nil {
			httpx.ServerError(w, "open session catalogue for search", err)
			return
		}
	}
	if !body.IncludePluginSessions {
		ids, err := catalogue.IDsByOrigin(ctx, s.historyOwner, sessioncatalog.Plugin)
		if err != nil {
			httpx.ServerError(w, "read plugin session IDs for search", err)
			return
		}
		pluginExcluded = append(pluginExcluded, ids...)
		bindings, err := s.handoffModule().PluginConversationIDs(ctx)
		if err != nil {
			httpx.ServerError(w, "read plugin conversation bindings for search", err)
			return
		}
		for id := range bindings {
			pluginExcluded = append(pluginExcluded, id)
		}
	}
	var matches []statev2.SessionTextMatch
	if !body.needsPostFilter() {
		matches, err = store.SearchSessionText(ctx, s.historyOwner, query, pluginExcluded...)
	} else {
		matches, err = s.searchSessionContentFiltered(ctx, store, catalogue, query, body, pluginExcluded)
	}
	if err != nil {
		httpx.ServerError(w, "search session conversation text", err)
		return
	}
	httpx.WriteJSON(w, struct {
		Matches  []statev2.SessionTextMatch `json:"matches"`
		Indexing bool                       `json:"indexing"`
	}{matches, !ready})
}

func (s *Server) searchSessionContentFiltered(
	ctx context.Context,
	store *statev2.DB,
	catalogue *sessioncatalog.Store,
	query string,
	req sessionContentSearchRequest,
	pluginExcluded []string,
) ([]statev2.SessionTextMatch, error) {
	scope := normalizeDirScope(req.Directory)
	var resolveDir func(string) string
	if scope != "" {
		var err error
		resolveDir, err = s.projectsModule().DirectoryResolver(ctx)
		if err != nil {
			return nil, err
		}
	}
	const pageSize = 40
	const resultLimit = 20
	out := make([]statev2.SessionTextMatch, 0, resultLimit)
	for offset := 0; len(out) < resultLimit; offset += pageSize {
		page, err := store.SearchSessionTextFiltered(ctx, s.historyOwner, query, statev2.SessionTextSearchFilter{
			ExcludedIDs: pluginExcluded,
			Limit:       pageSize,
			Offset:      offset,
		})
		if err != nil {
			return nil, err
		}
		if len(page) == 0 {
			break
		}
		scoped := page
		if scope != "" {
			scoped = make([]statev2.SessionTextMatch, 0, len(page))
			for _, m := range page {
				if matchesDirScope(resolveDir(m.Directory), scope) {
					scoped = append(scoped, m)
				}
			}
		}
		if len(scoped) > 0 {
			eligible, err := s.filterContentMatchVisibility(ctx, catalogue, scoped, req)
			if err != nil {
				return nil, err
			}
			for _, m := range eligible {
				out = append(out, m)
				if len(out) == resultLimit {
					break
				}
			}
		}
		if len(page) < pageSize {
			break
		}
	}
	return out, nil
}

func (s *Server) filterContentMatchVisibility(
	ctx context.Context,
	catalogue *sessioncatalog.Store,
	matches []statev2.SessionTextMatch,
	req sessionContentSearchRequest,
) ([]statev2.SessionTextMatch, error) {
	ids := make([]string, len(matches))
	for i, m := range matches {
		ids[i] = m.ID
	}
	entries, err := catalogue.GetMany(ctx, ids)
	if err != nil {
		return nil, err
	}
	rows := make([]db.Session, len(matches))
	creatorKeys := make([]state.Key, 0, len(matches)*2)
	for i, m := range matches {
		entry := entries[m.ID]
		platform := entry.Platform
		if platform == "" {
			platform = m.Platform
		}
		parentID := entry.ParentID
		if parentID == "" {
			parentID = entry.NativeParentID
		}
		rows[i] = db.Session{
			ID:          m.ID,
			Platform:    platform,
			Title:       m.Title,
			Directory:   m.Directory,
			TimeCreated: m.CreatedAt,
			TimeUpdated: m.UpdatedAt,
			ParentID:    parentID,
			Origin:      string(entry.Origin),
		}
		creatorKeys = append(creatorKeys, state.Key{Platform: platform, SessionID: m.ID})
		if sp := s.sessionStatePlatform(platform); sp != platform {
			creatorKeys = append(creatorKeys, state.Key{Platform: sp, SessionID: m.ID})
		}
	}
	creators, err := s.stateDB.SessionCreators(ctx, creatorKeys)
	if err != nil {
		return nil, err
	}
	if req.ExcludeArchived {
		if err := s.hydrateArchivedCandidateActivity(ctx, rows); err != nil {
			return nil, err
		}
	}
	if err := s.applySessionStateReadOnly(ctx, rows); err != nil {
		return nil, err
	}
	out := make([]statev2.SessionTextMatch, 0, len(matches))
	for i, row := range rows {
		creator := lookupSessionCreator(creators, row.Platform, s.sessionStatePlatform(row.Platform), row.ID)
		lineage, err := s.effectiveSearchLineage(ctx, catalogue, row, creator)
		if err != nil {
			return nil, err
		}
		if !req.IncludePluginSessions && lineage.plugin {
			continue
		}
		if req.ExcludeFactory && lineage.factory {
			continue
		}
		if req.ExcludeRoutines && lineage.routine {
			continue
		}
		if req.ExcludeChildren && lineage.child {
			continue
		}
		if row.SnoozedUntil > 0 {
			if req.ExcludeSnoozed {
				continue
			}
		} else if row.Archived && req.ExcludeArchived {
			continue
		}
		out = append(out, matches[i])
	}
	return out, nil
}

type searchLineage struct {
	child   bool
	factory bool
	routine bool
	plugin  bool
}

func (s *Server) effectiveSearchLineage(
	ctx context.Context,
	catalogue *sessioncatalog.Store,
	row db.Session,
	creator *state.SessionCreator,
) (searchLineage, error) {
	hasNonPluginCreator := creator != nil && creator.CreatorOrigin != string(sessioncatalog.Plugin)
	res := searchLineage{
		child:   row.ParentID != "" || hasNonPluginCreator,
		factory: row.Origin == string(sessioncatalog.Factory) || row.FactoryAttemptID != "",
		routine: row.Origin == string(sessioncatalog.Routine) || row.RoutineID != "",
		plugin:  row.Origin == string(sessioncatalog.Plugin),
	}
	// Walk parent and non-plugin creator links to inherit factory, routine, and
	// native-subagent plugin origins identically to sessionListFilters.ts.
	type step struct {
		id       string
		platform string
		viaChild bool // true when reached through native parentId
	}
	var next *step
	if row.ParentID != "" {
		next = &step{id: row.ParentID, platform: row.Platform, viaChild: true}
	} else if hasNonPluginCreator {
		next = &step{id: creator.CreatorSessionID, platform: creator.CreatorPlatform, viaChild: false}
	}
	seen := map[string]bool{row.ID: true}
	for next != nil && !seen[next.id] {
		seen[next.id] = true
		ancID, ancPlatform, viaChild := next.id, next.platform, next.viaChild
		next = nil
		var entry sessioncatalog.Session
		var hasEntry bool
		if got, err := catalogue.Get(ctx, ancID); err == nil {
			entry, hasEntry = got, true
			if entry.Platform != "" {
				ancPlatform = entry.Platform
			}
		} else if !errors.Is(err, sessioncatalog.ErrNotFound) {
			return res, err
		}
		ancRow := db.Session{ID: ancID, Platform: ancPlatform, Origin: string(entry.Origin)}
		if hasEntry {
			ancRow.ParentID = entry.ParentID
			if ancRow.ParentID == "" {
				ancRow.ParentID = entry.NativeParentID
			}
		}
		ancRows := []db.Session{ancRow}
		if err := s.applySessionStateReadOnly(ctx, ancRows); err != nil {
			return res, err
		}
		ancRow = ancRows[0]
		if ancRow.Origin == string(sessioncatalog.Factory) || ancRow.FactoryAttemptID != "" {
			res.factory = true
		}
		if ancRow.Origin == string(sessioncatalog.Routine) || ancRow.RoutineID != "" {
			res.routine = true
		}
		if ancRow.Origin == string(sessioncatalog.Plugin) && viaChild {
			res.plugin = true
		}
		if ancRow.ParentID != "" {
			next = &step{id: ancRow.ParentID, platform: ancPlatform, viaChild: viaChild}
			continue
		}
		ancCreator, err := s.getSessionCreatorAnyPlatform(ctx, ancPlatform, ancID)
		if err != nil {
			return res, err
		}
		if ancCreator != nil && ancCreator.CreatorOrigin != string(sessioncatalog.Plugin) {
			next = &step{id: ancCreator.CreatorSessionID, platform: ancCreator.CreatorPlatform, viaChild: false}
		}
	}
	return res, nil
}

func (s *Server) hydrateArchivedCandidateActivity(ctx context.Context, rows []db.Session) error {
	archived, err := s.stateDB.ArchivedSessions(ctx)
	if err != nil {
		return err
	}
	if len(archived) == 0 {
		return nil
	}
	archivedAtByID := make(map[string]int64, len(archived))
	for key, at := range archived {
		if prev, ok := archivedAtByID[key.SessionID]; !ok || at > prev {
			archivedAtByID[key.SessionID] = at
		}
	}
	for i := range rows {
		row := &rows[i]
		at, ok := archivedAtByID[row.ID]
		if !ok || row.TimeUpdated <= at {
			continue
		}
		sp := s.sessionStatePlatform(row.Platform)
		route := row.Platform
		if resolved, proven := s.publicSessionPlatform(sp, row.ID); proven {
			route = resolved
		}
		adapter, ok := s.registry.Get(platforms.ID(route))
		if !ok || !adapter.Available(ctx) {
			continue
		}
		summary, err := platforms.ReadSessionSummary(ctx, adapter, row.ID)
		if err != nil || summary == nil {
			continue
		}
		row.Status = summary.Status
		row.BackgroundTaskCount = summary.BackgroundTaskCount
		row.BackgroundServiceCount = summary.BackgroundServiceCount
		row.PendingPermission = summary.PendingPermission
		row.PendingQuestion = summary.PendingQuestion
		if summary.TimeUpdated > row.TimeUpdated {
			row.TimeUpdated = summary.TimeUpdated
		}
	}
	return nil
}

func lookupSessionCreator(creators map[state.Key]state.SessionCreator, platform, statePlatform, sessionID string) *state.SessionCreator {
	if c, ok := creators[state.Key{Platform: platform, SessionID: sessionID}]; ok {
		return &c
	}
	if statePlatform != platform {
		if c, ok := creators[state.Key{Platform: statePlatform, SessionID: sessionID}]; ok {
			return &c
		}
	}
	return nil
}

func (s *Server) getSessionCreatorAnyPlatform(ctx context.Context, platform, sessionID string) (*state.SessionCreator, error) {
	c, err := s.stateDB.GetSessionCreator(ctx, platform, sessionID)
	if err != nil || c != nil {
		return c, err
	}
	if sp := s.sessionStatePlatform(platform); sp != platform {
		return s.stateDB.GetSessionCreator(ctx, sp, sessionID)
	}
	return nil, nil
}

func normalizeDirScope(dir string) string {
	dir = strings.TrimSpace(dir)
	if dir == "" || dir == "/" {
		return dir
	}
	return strings.TrimRight(dir, "/")
}

func matchesDirScope(resolvedDir, scope string) bool {
	if scope == "" || scope == "/" {
		return true
	}
	resolvedDir = normalizeDirScope(resolvedDir)
	return resolvedDir == scope || strings.HasPrefix(resolvedDir, scope+"/")
}
