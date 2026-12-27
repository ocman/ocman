package server

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"sort"
	"sync"
	"time"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/httpx"
	"github.com/ocman/ocman/internal/module"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/state"
)

// handleSidebarSessions deliberately bypasses summary fanout and applySessionState.
// Each owner returns filtered metadata, flags and observations in one SQL query.
func (s *Server) handleSidebarSessions(w http.ResponseWriter, r *http.Request) {
	q := platforms.SidebarQuery{Directory: r.URL.Query().Get("dir"), Since: sidebarSince(r), Limit: httpx.QueryInt(r, "limit", 500), Offset: httpx.QueryInt(r, "offset", 0), Origin: r.URL.Query().Get("origin"), OriginID: r.URL.Query().Get("originId"), Sticky: r.URL.Query().Get("sticky") == "1"}
	if q.Limit < 0 || q.Offset < 0 {
		http.Error(w, "invalid sidebar page", http.StatusBadRequest)
		return
	}
	if q.Limit > 10000 || q.Offset > 1000000 {
		http.Error(w, "sidebar page too large", http.StatusBadRequest)
		return
	}
	if r.URL.Query().Get("view") == "running-count" {
		count, err := s.runningSessionCount(r.Context(), q)
		if err != nil {
			httpx.ServerError(w, "counting running sessions", err)
			return
		}
		httpx.WriteJSON(w, struct {
			Count int `json:"count"`
		}{count})
		return
	}
	s.writeSessionSnapshot(w, r, func() (any, error) {
		q.Since = sidebarSince(r)
		if r.URL.Query().Get("excludePluginSessions") == "1" {
			return s.sidebarSearchWithoutPlugins(r.Context(), q)
		}
		return s.sidebarSessionRows(r.Context(), q, false)
	})
}

func (s *Server) sidebarSessionRows(ctx context.Context, q platforms.SidebarQuery, strict bool) ([]db.Session, error) {
	conversations, err := s.conversationStateKeys(ctx)
	if err != nil {
		return nil, err
	}
	rows, _, err := s.sidebarSessionRowsFor(ctx, q, strict, conversations)
	return rows, err
}

// sidebarSessionRowsFor also returns the platform each remote owner's flags
// are stored under, by the owner's route.
func (s *Server) sidebarSessionRowsFor(ctx context.Context, q platforms.SidebarQuery, strict bool, conversations map[string]state.Key) ([]db.Session, map[string]string, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	// Resolve every identity from one registry read: an owner may disconnect
	// at any point after this, but its rows still belong to the same keys.
	entries := s.registry.Entries()
	adapters := make([]platforms.Platform, len(entries))
	remotePlatforms := map[string]string{}
	for i, entry := range entries {
		adapters[i] = entry.Platform
		if !isLocalAdapter(entry.Platform) {
			remotePlatforms[string(entry.Key)] = adapterStatePlatform(string(entry.Key), entry.Platform)
		}
	}
	var err error
	// Owners need the pinned and snoozed identities before they read a page.
	// The flags themselves are read afterwards, for the returned rows only.
	var sticky map[state.Key]bool
	if s.stateDB != nil {
		load := len(conversations) > 0
		for _, a := range adapters {
			load = load || !isLocalAdapter(a)
		}
		if load {
			sticky, err = s.stateDB.SidebarSticky(ctx)
			if err != nil {
				return nil, nil, err
			}
		}
	}
	var local platforms.SidebarGroupReader
	sources := []platforms.SidebarSource{}
	for _, a := range adapters {
		if isLocalAdapter(a) {
			reader, ok := a.(platforms.SidebarGroupReader)
			if !ok {
				return nil, nil, platforms.ErrUnsupported
			}
			source, err := reader.SidebarSource(ctx)
			if err != nil {
				return nil, nil, err
			}
			if local == nil {
				local = reader
			}
			key, _ := s.registry.KeyFor(a)
			source.RoutingKey = string(key)
			sources = append(sources, source)
		}
	}
	watches, err := s.stickyWatches(ctx, q)
	if err != nil {
		return nil, nil, err
	}
	results := make([][]db.Session, len(adapters))
	failures := make([]error, len(adapters))
	page := q
	page.Offset = 0
	if page.Limit > 0 {
		page.Limit += q.Offset
	}
	bindings, err := s.handoffModule().Sidebar(ctx)
	if err != nil {
		return nil, nil, err
	}
	retired := map[string]int{}
	include := map[string][]string{}
	originalByRoot := make(map[string]string, len(bindings))
	for _, b := range bindings {
		owner, _ := platforms.SplitPlatformID(b.Platform)
		retired[owner] += b.Retired
		originalByRoot[b.Root] = b.Original
		// Owners only know the execution; fetch pinned and snoozed conversations.
		if sticky[conversations[b.Binding]] {
			include[b.Platform] = append(include[b.Platform], b.Binding)
		}
	}
	var localRows []db.Session
	// Start remote reads before the local query so owner latency overlaps.
	var wg sync.WaitGroup
	for i, a := range adapters {
		if isLocalAdapter(a) {
			continue
		}
		wg.Add(1)
		go func(i int, a platforms.Platform, ctx context.Context) {
			defer wg.Done()
			if !isLocalAdapter(a) {
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(ctx, 2*time.Second)
				defer cancel()
			}
			reader, ok := a.(platforms.SidebarReader)
			if !ok {
				failures[i] = platforms.ErrUnsupported
				return
			}
			remotePage := page
			statePlatform := s.sessionStatePlatform(string(a.ID()))
			remotePage.IncludeIDs = append([]string(nil), page.IncludeIDs...)
			owner, _ := platforms.SplitPlatformID(string(a.ID()))
			if remotePage.Limit > 0 {
				remotePage.Limit += retired[owner]
			}
			remotePage.IncludeIDs = append(remotePage.IncludeIDs, include[string(a.ID())]...)
			remotePage.IncludeIDs = append(remotePage.IncludeIDs, sessionsOn(sticky, statePlatform)...)
			// Remote owners add their own watches; these are legacy hub rows.
			remotePage.StickyIDs = append(slices.Clone(page.StickyIDs), watchedSessions(watches, string(a.ID()), statePlatform)...)
			results[i], failures[i] = reader.SidebarSessions(ctx, remotePage)
		}(i, a, ctx)
	}
	if local != nil {
		localPage := page
		if localPage.Limit > 0 {
			localPage.Limit += retired[""]
		}
		localPage.IncludeIDs = slices.Clone(page.IncludeIDs)
		for _, source := range sources {
			localPage.IncludeIDs = append(localPage.IncludeIDs, include[source.RoutingKey]...)
			localPage.StickyIDs = append(localPage.StickyIDs, watchedSessions(watches, source.RoutingKey, s.sessionStatePlatform(source.RoutingKey))...)
		}
		localRows, err = local.SidebarSessionsFor(ctx, sources, localPage)
		if err != nil {
			cancel()
			wg.Wait()
			return nil, nil, err
		}
		for i := range localRows {
			s.registry.RememberSessions(platforms.ID(localRows[i].Platform), localRows[i:i+1])
		}
	}
	wg.Wait()
	shown := newSidebarFlagKeys(conversations)
	shown.addConversations(localRows)
	remoteRows := 0
	for i, rows := range results {
		if failures[i] != nil {
			continue
		}
		key := entries[i].Key
		for j := range rows {
			rows[j].Platform = string(key)
		}
		s.registry.RememberSessions(key, rows)
		shown.addRemote(rows, remotePlatforms[string(key)])
		remoteRows += len(rows)
	}
	flags, err := s.sidebarFlags(ctx, shown)
	if err != nil {
		return nil, nil, err
	}
	applyConversationFlags(localRows, conversations, flags)
	all := slices.Grow(append([]db.Session{}, localRows...), remoteRows)
	for i, rows := range results {
		if failures[i] != nil {
			continue
		}
		if s.stateDB != nil {
			applyRemoteSidebarFlags(rows, flags, remotePlatforms[string(entries[i].Key)])
		}
		applyConversationFlags(rows, conversations, flags)
		if q.Since > 0 {
			kept := rows[:0]
			for _, row := range rows {
				if !row.Archived || row.TimeUpdated >= q.Since || row.Status == db.StatusBusy || row.Pinned || row.SnoozedUntil > 0 || row.PendingPermission || row.PendingQuestion {
					kept = append(kept, row)
				}
			}
			rows = kept
		}
		all = append(all, rows...)
	}
	if strict {
		if err := errors.Join(failures...); err != nil {
			return nil, nil, err
		}
	}
	if err := s.holdArchivedSetup(ctx, all); err != nil {
		return nil, nil, err
	}
	proj, projectErr := s.handoffModule().LoadProjection(ctx)
	if projectErr != nil {
		return nil, nil, projectErr
	}
	all = proj.Apply(all)
	// Watches follow the public ID, which a switch during the owner reads keeps.
	if err := s.overlayPRWatchTasks(ctx, all, conversations); err != nil {
		return nil, nil, err
	}
	sort.SliceStable(all, func(i, j int) bool {
		if all[i].TimeUpdated == all[j].TimeUpdated {
			return all[i].ID < all[j].ID
		}
		return all[i].TimeUpdated > all[j].TimeUpdated
	})
	if q.Offset >= len(all) {
		all = []db.Session{}
	} else {
		all = all[q.Offset:]
		if q.Limit > 0 && len(all) > q.Limit {
			all = trimSidebarPage(all, q)
		}
	}
	if err := s.enrichSidebarCreators(ctx, all, originalByRoot); err != nil {
		return nil, nil, err
	}
	proj.ApplyCreators(all)
	return all, remotePlatforms, nil
}

// stickyWatches lists PR watches and pending deliveries held in this
// process's state. Owner pages cannot see this application background work,
// so a sticky first page passes it as sticky identities.
func (s *Server) stickyWatches(ctx context.Context, q platforms.SidebarQuery) (map[state.Key]int, error) {
	if !q.Sticky || q.Limit == 0 || q.Offset > 0 || s.stateDB == nil {
		return nil, nil
	}
	return s.prWorkflowModule().BackgroundCounts(ctx)
}

// watchedSessions returns watched session IDs stored under either identity
// of one platform: its route or its session-state platform.
func watchedSessions(watches map[state.Key]int, route, statePlatform string) []string {
	var ids []string
	for key := range watches {
		if key.Platform == route || key.Platform == statePlatform {
			ids = append(ids, key.SessionID)
		}
	}
	slices.Sort(ids)
	return slices.Compact(ids)
}

// SidebarWatchIDs serves an owner's sticky sidebar pages requested by a hub.
// Watches live with the session's owner, which the hub cannot read.
func (s *Server) SidebarWatchIDs(ctx context.Context, platform string) ([]string, error) {
	watches, err := s.stickyWatches(ctx, platforms.SidebarQuery{Sticky: true, Limit: 1})
	if err != nil {
		return nil, err
	}
	return watchedSessions(watches, platform, s.sessionStatePlatform(platform)), nil
}

// sessionsOn returns the session IDs stored under one session-state platform.
func sessionsOn(keys map[state.Key]bool, statePlatform string) []string {
	var ids []string
	for key := range keys {
		if key.Platform == statePlatform {
			ids = append(ids, key.SessionID)
		}
	}
	return ids
}

// trimSidebarPage cuts a merged page to its limit. A sticky first page keeps
// older rows that must stay visible regardless of recency.
func trimSidebarPage(rows []db.Session, q platforms.SidebarQuery) []db.Session {
	if !q.Sticky || q.Offset > 0 {
		return rows[:q.Limit]
	}
	kept := rows[:q.Limit]
	for _, row := range rows[q.Limit:] {
		if row.Pinned || row.SnoozedUntil > 0 || row.Status == db.StatusBusy || row.PendingPermission || row.PendingQuestion ||
			row.BackgroundTaskCount > 0 || row.BackgroundServiceCount > 0 || slices.Contains(q.IncludeIDs, row.ID) {
			kept = append(kept, row)
		}
	}
	return kept
}

func (s *Server) supportsSidebar() bool {
	if s.registry == nil {
		return false
	}
	for _, a := range s.registry.Platforms() {
		if isLocalAdapter(a) {
			if _, ok := a.(platforms.SidebarGroupReader); !ok {
				return false
			}
		} else if _, ok := a.(platforms.SidebarReader); !ok {
			return false
		}
	}
	return true
}

func (s *Server) sidebarModules() []module.Module {
	var modules []module.Module
	if s.registry == nil {
		return modules
	}
	for _, adapter := range s.registry.Platforms() {
		if owner, ok := adapter.(interface{ SidebarModule() module.Module }); ok {
			modules = append(modules, owner.SidebarModule())
		}
	}
	return modules
}
