package server

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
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
		return s.notificationSidebarRows(ctx, platforms.SidebarQuery{Since: since, Limit: limit}, false)
	}
	all := sortAndLimitSessions(s.fanOutSessions(ctx, "", since, nil), limit)
	return all, s.applyNotifySessionState(ctx, all)
}

// notificationSidebarRows reuses the PR watches the sidebar read already
// overlaid: counting them again would ask every remote twice per snapshot.
func (s *Server) notificationSidebarRows(ctx context.Context, q platforms.SidebarQuery, strict bool) ([]db.Session, error) {
	conversations, err := s.conversationStateKeys(ctx)
	if err != nil {
		return nil, err
	}
	all, err := s.sidebarSessionRowsFor(ctx, q, strict, conversations)
	if err != nil {
		return nil, err
	}
	read := slices.Clone(all)
	if err := s.applyUserFlags(ctx, all, conversations, true); err != nil {
		return nil, err
	}
	// An owner that disconnected since no longer resolves to the key its flags
	// are stored under. Losing them would alert for a read or archived session.
	for i := range all {
		all[i].Seen = all[i].Seen || read[i].Seen
		all[i].Archived = all[i].Archived || read[i].Archived
	}
	return all, nil
}

// notificationEntriesForSessions expects rows with their user state applied.
func (s *Server) notificationEntriesForSessions(ctx context.Context, all []db.Session, push, includeDone bool) ([]notifyEntry, error) {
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
	shown := make([]*db.Session, 0, len(all))
	for i := range all {
		se := &all[i]
		if se.Archived || se.Origin == string(sessioncatalog.Plugin) || se.RoutineID != "" || routines[state.Key{Platform: se.Platform, SessionID: se.ID}] != "" {
			continue
		}
		shown = append(shown, se)
	}
	reads := s.readNotifyPrompts(ctx, shown, push)
	out := make([]notifyEntry, 0, len(shown))
	for i, se := range shown {
		read := reads[i]
		if push && read.err != nil {
			return nil, fmt.Errorf("reading notification prompts for %s/%s: %w", se.Platform, se.ID, read.err)
		}
		pendingPermission := se.PendingPermission && !read.deferred
		hasPrompt := pendingPermission || se.PendingQuestion
		isUnseenTerminal := (se.Status == db.StatusError || se.Status == db.StatusInterrupted || (se.Status == db.StatusWaiting && !read.deferred) || (includeDone && se.Status == db.StatusDone)) && !se.Seen
		if !hasPrompt && !isUnseenTerminal {
			continue
		}
		entry := notifyEntry{
			platform: se.Platform, executionID: executionID(se), terminalEligible: isUnseenTerminal,
			ID: se.ID, Platform: se.Platform, Status: se.Status, Seen: se.Seen,
			PendingPermission: pendingPermission, PendingQuestion: se.PendingQuestion,
			Title: se.Title, Directory: se.Directory,
			SuppressTerminal: read.deferred && se.Status == db.StatusWaiting,
		}
		// A failed read keeps the row's flags, so its prompts still alert.
		if pendingPermission && read.permissions != nil {
			entry.Permissions, entry.PendingPermission = &read.permissions, len(read.permissions) > 0
		}
		if se.PendingQuestion && read.questions != nil {
			entry.Questions, entry.PendingQuestion = &read.questions, len(read.questions) > 0
		}
		if entry.PendingPermission || entry.PendingQuestion || entry.terminalEligible {
			out = append(out, entry)
		}
	}
	return out, nil
}

func executionID(session *db.Session) string {
	return cmp.Or(session.ExecutionID, session.ID)
}

// notifyPromptRead is one row's prompts. A nil slice means that kind was not
// pending or could not be read.
type notifyPromptRead struct {
	permissions, questions []notifyPrompt
	deferred               bool // auto-approve still handles every pending permission
	err                    error
}

// readNotifyPrompts reads each pending row's prompts once. Every owner's reads
// share one bounded budget, in parallel, so a stalled remote cannot hold
// healthy owners behind a serial scan.
func (s *Server) readNotifyPrompts(ctx context.Context, rows []*db.Session, push bool) []notifyPromptRead {
	reads := make([]notifyPromptRead, len(rows))
	if s.registry == nil {
		return reads
	}
	ctx, cancel := context.WithTimeout(ctx, remoteFanoutTimeout)
	defer cancel()
	var wg sync.WaitGroup
	for i, row := range rows {
		if !row.PendingPermission && !row.PendingQuestion {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			reads[i] = s.readRowPrompts(ctx, row, push)
		}()
	}
	wg.Wait()
	return reads
}

func (s *Server) readRowPrompts(ctx context.Context, row *db.Session, push bool) (read notifyPromptRead) {
	adapter, ok := s.registry.Get(platforms.ID(row.Platform))
	if !ok {
		read.err = platforms.ErrNotFound
		return read
	}
	remote := isRemotePlatformID(row.Platform)
	var permissions, questions []platforms.LivePrompt
	var permissionErr, questionErr error
	if cached, ok := adapter.(interface {
		NotificationPrompts(context.Context, string) ([]platforms.LivePrompt, []platforms.LivePrompt, error)
	}); ok {
		permissions, questions, permissionErr = cached.NotificationPrompts(ctx, executionID(row))
		questionErr = permissionErr
	} else if remote {
		if row.PendingPermission {
			permissions, permissionErr = adapter.ListPermissions(ctx, executionID(row))
		}
		if row.PendingQuestion {
			questions, questionErr = adapter.ListQuestions(ctx, executionID(row))
		}
	} else {
		// Without identities the row's flags stay, unless auto-approve has them.
		if row.PendingPermission {
			if permissions, permissionErr = adapter.ListPermissions(ctx, executionID(row)); permissionErr == nil {
				read.deferred, permissionErr = s.permissionsDeferred(ctx, adapter, row, permissions, push)
			}
		}
		read.err = errors.Join(platforms.ErrUnsupported, permissionErr)
		return read
	}
	if row.PendingPermission && permissionErr == nil {
		read.deferred, permissionErr = s.permissionsDeferred(ctx, adapter, row, permissions, push)
		if !read.deferred {
			if remote {
				permissions = withoutDeferred(permissions, push)
			}
			read.permissions = notifyPromptIdentities(row, permissions)
			if len(read.permissions) != len(permissions) {
				permissionErr = errors.Join(permissionErr, errors.New("permission prompt missing identity"))
			}
		}
	}
	if row.PendingQuestion && questionErr == nil {
		read.questions = notifyPromptIdentities(row, questions)
		if len(read.questions) != len(questions) {
			questionErr = errors.New("question prompt missing identity")
		}
	}
	read.err = errors.Join(permissionErr, questionErr)
	return read
}

func hasPromptIdentity(prompt platforms.LivePrompt) bool {
	id, _ := prompt["id"].(string)
	sid, _ := prompt["sessionID"].(string)
	return id != "" && sid != ""
}

// notifyPromptIdentities returns a non-nil list of the prompts with an identity.
func notifyPromptIdentities(row *db.Session, prompts []platforms.LivePrompt) []notifyPrompt {
	out := []notifyPrompt{}
	for _, prompt := range prompts {
		if !hasPromptIdentity(prompt) {
			continue
		}
		id, sid := prompt["id"].(string), prompt["sessionID"].(string)
		// Resolved events name the public conversation.
		if sid == executionID(row) {
			sid = row.ID
		}
		out = append(out, notifyPrompt{Platform: row.Platform, SessionID: sid, RequestID: id})
	}
	return out
}

// ownerDefersPrompt reads a remote owner's judge decision. Push treats a
// prompt without one as deferred. A malformed prompt is never deferred, so it
// is reported instead of hidden.
func ownerDefersPrompt(prompt platforms.LivePrompt, push bool) bool {
	deferred, known := prompt[platforms.NotificationDeferredField].(bool)
	return hasPromptIdentity(prompt) && (deferred || (push && !known))
}

// withoutDeferred returns the prompts their remote owner does not defer.
func withoutDeferred(prompts []platforms.LivePrompt, push bool) []platforms.LivePrompt {
	var out []platforms.LivePrompt
	for _, prompt := range prompts {
		if !ownerDefersPrompt(prompt, push) {
			out = append(out, prompt)
		}
	}
	return out
}

// permissionsDeferred reports whether auto-approve still handles every one of
// the row's pending permissions.
func (s *Server) permissionsDeferred(ctx context.Context, adapter platforms.Platform, row *db.Session, prompts []platforms.LivePrompt, push bool) (bool, error) {
	if len(prompts) == 0 {
		return false, nil
	}
	if isRemotePlatformID(row.Platform) {
		return len(withoutDeferred(prompts, push)) == 0, nil
	}
	if !adapter.Capabilities().AutoApprove {
		return false, nil
	}
	enabled := s.AutoApproveDefault()
	if s.stateDB != nil {
		value, exists, err := s.stateDB.GetAutoApprove(ctx, row.Platform, executionID(row))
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
	for _, prompt := range prompts {
		permissionID, _ := prompt["id"].(string)
		promptSessionID, _ := prompt["sessionID"].(string)
		if permissionID == "" || promptSessionID == "" || !s.aaSvc().DeferPermissionNotification(promptSessionID, permissionID) {
			return false, nil
		}
	}
	return true, nil
}
