package server

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/httpx"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/sessioncatalog"
	"github.com/ocman/ocman/internal/state"
)

// notifyEntry is the bounded payload shared by all notification consumers.
// Prompt identities let the browser reconcile a resolution that happened
// while the snapshot was in flight, including prompts on native children.
type notifyEntry struct {
	platform          string
	executionID       string // what the platform's adapter and per-execution state know
	terminalEligible  bool
	push              bool
	ID                string           `json:"id"`
	Platform          string           `json:"platform,omitempty"`
	Status            db.SessionStatus `json:"status"`
	Seen              bool             `json:"seen"`
	PendingPermission bool             `json:"pendingPermission,omitempty"`
	PendingQuestion   bool             `json:"pendingQuestion,omitempty"`
	Title             string           `json:"title,omitempty"`
	Directory         string           `json:"directory,omitempty"`
	Permissions       *[]notifyPrompt  `json:"permissions,omitempty"`
	Questions         *[]notifyPrompt  `json:"questions,omitempty"`
	SuppressTerminal  bool             `json:"suppressTerminal,omitempty"`
}

type notifyPrompt struct {
	Platform  string `json:"platform"`
	SessionID string `json:"sessionId"`
	RequestID string `json:"requestId"`
}

// Only pending prompts and unseen waiting/error/interrupted sessions can
// contribute to notification state; keep the response small.
func (s *Server) handleSessionsNotify(w http.ResponseWriter, r *http.Request) {
	s.writeSessionSnapshot(w, r, func() (any, error) {
		return s.readSessionsNotify(r)
	})
}

func (s *Server) readSessionsNotify(r *http.Request) ([]notifyEntry, error) {
	since := sidebarSince(r)
	limit := httpx.QueryInt(r, "limit", 500)
	if limit < 0 {
		limit = 500
	}
	var out []notifyEntry
	var err error
	if r.URL.Query().Get("includeDone") == "1" {
		all, readErr := s.notificationSessionRows(r.Context(), since, limit)
		if readErr != nil {
			return nil, readErr
		}
		out, err = s.notificationEntriesForSessions(r.Context(), all, false, true)
	} else {
		out, err = s.notificationEntries(r.Context(), since, limit)
	}
	return out, err
}

func (s *Server) notificationEntries(ctx context.Context, since int64, limit int) ([]notifyEntry, error) {
	all, err := s.notificationSessionRows(ctx, since, limit)
	if err != nil {
		return nil, err
	}
	return s.notificationEntriesForSessions(ctx, all, false, false)
}

func (s *Server) notificationSessionRows(ctx context.Context, since int64, limit int) ([]db.Session, error) {
	if s.supportsSidebar() {
		return s.sidebarSessionRows(ctx, platforms.SidebarQuery{Since: since, Limit: limit}, false)
	}
	return sortAndLimitSessions(s.fanOutSessions(ctx, "", since, nil), limit), nil
}

func (s *Server) notificationEntriesForSessions(ctx context.Context, all []db.Session, push, includeDone bool) ([]notifyEntry, error) {
	if err := s.applyNotifySessionState(ctx, all); err != nil {
		return nil, err
	}
	if err := s.sessions.WaitForRoutineCreation(ctx); err != nil {
		return nil, err
	}
	routineKeys := make([]state.Key, 0, len(all))
	for i := range all {
		routineKeys = append(routineKeys, state.Key{Platform: all[i].Platform, SessionID: all[i].ID})
	}
	routines, err := s.stateDB.RoutineSessionsFor(ctx, routineKeys)
	if err != nil {
		return nil, err
	}
	out := make([]notifyEntry, 0, len(all))
	for i := range all {
		se := &all[i]
		if se.Archived || se.Origin == string(sessioncatalog.Plugin) || se.RoutineID != "" || routines[state.Key{Platform: se.Platform, SessionID: se.ID}] != "" {
			continue
		}
		deferredPermission := false
		if se.PendingPermission {
			var err error
			deferredPermission, err = s.deferPermissionNotification(ctx, se, push)
			if push && err != nil {
				return nil, err
			}
		}
		pendingPermission := se.PendingPermission && !deferredPermission
		hasPrompt := pendingPermission || se.PendingQuestion
		isUnseenTerminal := (se.Status == db.StatusError || se.Status == db.StatusInterrupted || (se.Status == db.StatusWaiting && !deferredPermission) || (includeDone && se.Status == db.StatusDone)) && !se.Seen
		if !hasPrompt && !isUnseenTerminal {
			continue
		}
		entry := notifyEntry{
			push:     push,
			platform: se.Platform, executionID: executionID(se), terminalEligible: isUnseenTerminal,
			ID: se.ID, Platform: se.Platform, Status: se.Status, Seen: se.Seen,
			PendingPermission: pendingPermission, PendingQuestion: se.PendingQuestion,
			Title: se.Title, Directory: se.Directory,
			SuppressTerminal: deferredPermission && se.Status == db.StatusWaiting,
		}
		out = append(out, entry)
	}
	if err := s.enrichNotifyPrompts(ctx, all, out); push && err != nil {
		return nil, err
	}
	eligible := out[:0]
	for _, entry := range out {
		if entry.PendingPermission || entry.PendingQuestion || entry.terminalEligible {
			eligible = append(eligible, entry)
		}
	}
	return eligible, nil
}

func executionID(session *db.Session) string {
	return cmp.Or(session.ExecutionID, session.ID)
}

// Every owner's identity reads share one bounded budget, in parallel, so a
// stalled remote cannot hold healthy owners behind a serial question scan.
func (s *Server) enrichNotifyPrompts(ctx context.Context, sessions []db.Session, entries []notifyEntry) error {
	ctx, cancel := context.WithTimeout(ctx, remoteFanoutTimeout)
	defer cancel()
	// Entry ordering matches the filtered session ordering.
	var wg sync.WaitGroup
	errorsByEntry := make([]error, len(entries))
	index := 0
	for i := range sessions {
		if index >= len(entries) {
			break
		}
		if entries[index].ID != sessions[i].ID || entries[index].platform != sessions[i].Platform {
			continue
		}
		entry, row := &entries[index], &sessions[i]
		entryIndex := index
		index++
		wg.Add(1)
		go func() {
			defer wg.Done()
			errorsByEntry[entryIndex] = s.notifyPromptIdentities(ctx, row, entry)
		}()
	}
	wg.Wait()
	return errors.Join(errorsByEntry...)
}

func (s *Server) notifyPromptIdentities(ctx context.Context, session *db.Session, entry *notifyEntry) error {
	if s.registry == nil || (!entry.PendingPermission && !entry.PendingQuestion) {
		return nil
	}
	adapter, ok := s.registry.Get(platforms.ID(session.Platform))
	if !ok {
		return fmt.Errorf("notification platform %s disappeared", session.Platform)
	}
	var permissions, questions []platforms.LivePrompt
	var permissionErr, questionErr error
	if cached, ok := adapter.(interface {
		NotificationPrompts(context.Context, string) ([]platforms.LivePrompt, []platforms.LivePrompt, error)
	}); ok {
		permissions, questions, permissionErr = cached.NotificationPrompts(ctx, entry.executionID)
		questionErr = permissionErr
	} else if isRemotePlatformID(session.Platform) {
		if entry.PendingPermission {
			permissions, permissionErr = adapter.ListPermissions(ctx, entry.executionID)
		}
		if entry.PendingQuestion {
			questions, questionErr = adapter.ListQuestions(ctx, entry.executionID)
		}
	} else {
		return platforms.ErrUnsupported
	}
	refs := func(prompts []platforms.LivePrompt, permission bool) ([]notifyPrompt, int) {
		out := []notifyPrompt{}
		filtered := 0
		for _, prompt := range prompts {
			id, _ := prompt["id"].(string)
			sid, _ := prompt["sessionID"].(string)
			if id != "" && sid != "" {
				deferred, known := prompt[platforms.NotificationDeferredField].(bool)
				if permission && isRemotePlatformID(session.Platform) && (deferred || (entry.push && !known)) {
					filtered++
					continue
				}
				// Resolved events name the public conversation.
				if sid == entry.executionID {
					sid = session.ID
				}
				out = append(out, notifyPrompt{Platform: session.Platform, SessionID: sid, RequestID: id})
			}
		}
		return out, filtered
	}
	if entry.PendingPermission && permissionErr == nil {
		identities, filtered := refs(permissions, true)
		if len(identities)+filtered != len(permissions) {
			permissionErr = errors.New("permission prompt missing identity")
		}
		entry.Permissions = &identities
		entry.PendingPermission = len(identities) > 0
	}
	if entry.PendingQuestion && questionErr == nil {
		identities, filtered := refs(questions, false)
		if len(identities)+filtered != len(questions) {
			questionErr = errors.New("question prompt missing identity")
		}
		entry.Questions = &identities
		entry.PendingQuestion = len(identities) > 0
	}
	if err := errors.Join(permissionErr, questionErr); err != nil {
		return fmt.Errorf("reading notification prompts for %s/%s: %w", session.Platform, session.ID, err)
	}
	return nil
}

func (s *Server) deferPermissionNotification(ctx context.Context, session *db.Session, push bool) (bool, error) {
	if s.registry == nil {
		return false, nil
	}
	adapter, ok := s.registry.Get(platforms.ID(session.Platform))
	if !ok {
		return false, platforms.ErrNotFound
	}
	if isRemotePlatformID(session.Platform) {
		prompts, err := adapter.ListPermissions(ctx, executionID(session))
		if err != nil || len(prompts) == 0 {
			return false, err
		}
		for _, prompt := range prompts {
			deferred, known := prompt[platforms.NotificationDeferredField].(bool)
			if !deferred && (!push || known) {
				return false, nil
			}
		}
		return true, nil
	}
	if !adapter.Capabilities().AutoApprove {
		return false, nil
	}
	enabled := s.AutoApproveDefault()
	if s.stateDB != nil {
		value, exists, err := s.stateDB.GetAutoApprove(ctx, session.Platform, executionID(session))
		if err != nil {
			return false, err
		}
		if exists {
			enabled = value
		}
	}
	if !enabled {
		return false, nil
	}
	prompts, err := adapter.ListPermissions(ctx, executionID(session))
	if err != nil || len(prompts) == 0 {
		return false, err
	}
	for _, prompt := range prompts {
		permissionID, _ := prompt["id"].(string)
		promptSessionID, _ := prompt["sessionID"].(string)
		if permissionID == "" || promptSessionID == "" || !s.aaSvc().DeferPermissionNotification(promptSessionID, permissionID) {
			return false, nil
		}
	}
	return true, nil
}
