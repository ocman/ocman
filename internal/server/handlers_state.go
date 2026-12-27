package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/httpx"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/state"
)

// resolvePlatformIDForState returns the platform ID owning a session
// for state.db operations. The caller may also pass an explicit
// platform string in the request body to short-circuit the lookup
// (used when archiving / marking-seen a session whose platform the
// client already knows from its local cache). Empty platform triggers
// a registry reverse lookup.
func (s *Server) resolvePlatformIDForState(w http.ResponseWriter, r *http.Request, sessionID, platform string) (string, bool) {
	if platform != "" {
		if _, ok := s.registry.Get(platforms.ID(platform)); !ok {
			http.Error(w, "unknown platform", http.StatusBadRequest)
			return "", false
		}
		statePlatform := s.sessionStatePlatform(platform)
		if statePlatform != platform {
			if _, ok := s.publicSessionPlatform(platform, sessionID); !ok {
				http.Error(w, "session not found", http.StatusNotFound)
				return "", false
			}
		}
		return statePlatform, true
	}
	p, ok := s.registry.PlatformForSession(r.Context(), sessionID)
	if !ok {
		http.Error(w, "session not found", http.StatusNotFound)
		return "", false
	}
	key, _ := s.registry.KeyFor(p)
	return s.sessionStatePlatform(string(key)), true
}

// validateStateRequest is the shared preamble of the session state
// mutation handlers (seen / archive / pin): validate the session ID and
// resolve the owning platform, writing the HTTP error itself on
// failure. Returns the platform ID and whether to proceed.
func (s *Server) validateStateRequest(w http.ResponseWriter, r *http.Request, sessionID, platform string) (string, bool) {
	if !httpx.ValidID(sessionID) {
		http.Error(w, "invalid session ID", http.StatusBadRequest)
		return "", false
	}
	return s.resolvePlatformIDForState(w, r, sessionID, platform)
}

func (s *Server) handleSeenSession(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Platform           string `json:"platform"`
		SessionID          string `json:"sessionId"`
		SessionTimeUpdated int64  `json:"timeUpdated"`
		Interrupted        bool   `json:"interrupted"`
	}
	if !httpx.ReadJSON(w, r, httpx.MaxRequestBody, &req) {
		return
	}
	if req.SessionTimeUpdated <= 0 {
		http.Error(w, "timeUpdated is required", http.StatusBadRequest)
		return
	}
	platform, a, ok := s.stateTarget(w, r, req.SessionID, req.Platform)
	if !ok {
		return
	}
	if a.Root != "" {
		req.SessionID = a.Root
	}

	if err := s.stateDB.MarkSessionSeen(r.Context(), platform, req.SessionID, req.SessionTimeUpdated, req.Interrupted); err != nil {
		httpx.ServerError(w, "updating seen session state", err)
		return
	}
	eventPlatform, eventID := s.stateEventTarget(platform, req.SessionID)
	s.broadcastSidebarChanged(eventPlatform, eventID)
	payload, _ := json.Marshal(map[string]string{"sessionID": eventID, "platform": eventPlatform})
	s.broadcastGlobalEvent("ocman.session.seen", payload)

	httpx.WriteJSON(w, map[string]bool{"ok": true})
}

func (s *Server) handleArchiveSession(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Platform           string `json:"platform"`
		SessionID          string `json:"sessionId"`
		SessionTimeUpdated int64  `json:"timeUpdated"`
		Archived           bool   `json:"archived"`
	}
	if !httpx.ReadJSON(w, r, httpx.MaxRequestBody, &req) {
		return
	}
	if req.Archived && req.SessionTimeUpdated <= 0 {
		http.Error(w, "timeUpdated is required", http.StatusBadRequest)
		return
	}
	platform, a, ok := s.stateTarget(w, r, req.SessionID, req.Platform)
	if !ok {
		return
	}
	if a.Root != "" {
		req.SessionID = a.Root
	}

	if err := s.setSessionArchived(r.Context(), platform, req.SessionID, req.SessionTimeUpdated, req.Archived); err != nil {
		httpx.ServerError(w, "updating archived session state", err)
		return
	}
	httpx.WriteJSON(w, map[string]bool{"ok": true})
}

// setSessionArchived is the shared archive mutation behind the HTTP route and
// the MCP sessions tool. timeUpdated is the session's last update as seen by
// the caller; it is ignored when unarchiving. Either direction supersedes a
// pending deferred archive, in the same step as the write so a deferred
// archive claimed concurrently cannot land after it.
func (s *Server) setSessionArchived(ctx context.Context, platform, sessionID string, timeUpdated int64, archived bool) error {
	key, err := s.stateKeyFor(ctx, platform, sessionID)
	if err != nil {
		return err
	}
	platform, sessionID = key.Platform, key.SessionID
	unlock := s.deferredArchives.lock()
	defer unlock()
	s.deferredArchives.cancelLocked(platform, sessionID)
	return s.writeSessionArchived(ctx, platform, sessionID, timeUpdated, archived)
}

// writeSessionArchived persists and broadcasts archive state. Callers hold
// the deferredArchives lock; it does not take it again.
func (s *Server) writeSessionArchived(ctx context.Context, platform, sessionID string, timeUpdated int64, archived bool) error {
	platform = s.sessionStatePlatform(platform)
	var err error
	if archived {
		// The client's timeUpdated comes from its cached sidebar row,
		// which can lag the session's real time_updated (the adapter's
		// sessions cache has a multi-second TTL, and a busy session
		// keeps advancing). Storing the stale value verbatim made the
		// next applySessionState pass see TimeUpdated > archivedAtUpdate
		// and immediately auto-unarchive — archived sessions bounced
		// back into the sidebar. Clamp to "now" so only activity
		// strictly after the archive click resurfaces the session.
		//
		// Only clamp for LOCAL sessions: TimeUpdated then shares the
		// hub's clock. For a remote session TimeUpdated originates on the
		// remote's clock; clamping to the hub's now and comparing against
		// a remote-clock TimeUpdated (which can run ahead) auto-unarchives
		// on the next poll/reconnect — the archive never sticks. The
		// client-reported value is the same remote clock the later
		// applySessionState comparison uses, so store it verbatim.
		ts := timeUpdated
		if remoteID, _ := platforms.SplitPlatformID(platform); remoteID == "" {
			if now := time.Now().UnixMilli(); now > ts {
				ts = now
			}
		}
		err = s.stateDB.ArchiveSession(ctx, platform, sessionID, ts)
	} else {
		err = s.restoreSession(ctx, platform, sessionID)
	}
	if err != nil {
		return err
	}

	eventPlatform, eventID := s.stateEventTarget(platform, sessionID)
	payload, _ := json.Marshal(map[string]any{
		"sessionID": eventID, "platform": eventPlatform,
		"patch": map[string]any{"archived": archived, "snoozedUntil": 0},
	})
	s.broadcastGlobalEvent("ocman.session.changed", payload)
	return nil
}

func (s *Server) handlePinSession(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Platform  string `json:"platform"`
		SessionID string `json:"sessionId"`
		Pinned    bool   `json:"pinned"`
	}
	if !httpx.ReadJSON(w, r, httpx.MaxRequestBody, &req) {
		return
	}
	platform, a, ok := s.stateTarget(w, r, req.SessionID, req.Platform)
	if !ok {
		return
	}
	if a.Root != "" {
		req.SessionID = a.Root
	}
	var err error
	if req.Pinned {
		err = s.stateDB.PinSession(r.Context(), platform, req.SessionID)
	} else {
		err = s.stateDB.UnpinSession(r.Context(), platform, req.SessionID)
	}
	if err != nil {
		httpx.ServerError(w, "updating pinned session state", err)
		return
	}
	s.broadcastSidebarChanged(s.stateEventTarget(platform, req.SessionID))
	httpx.WriteJSON(w, map[string]bool{"ok": true})
}

// applySingleSessionState overlays user state for one session.
func (s *Server) applySingleSessionState(ctx context.Context, session *db.Session) error {
	key, err := s.stateKeyFor(ctx, session.Platform, session.ID)
	if err != nil {
		return err
	}
	row := []db.Session{*session}
	if err := s.applySessionStateFor(ctx, row, map[string]state.Key{session.ID: key}, true); err != nil {
		return err
	}
	*session = row[0]
	return nil
}

// applySessionState overlays archive/seen/pin flags from state.db onto a
// session slice. Newer activity resurfaces archived sessions according to
// the user's preference: any activity, or only after the session halts.
func (s *Server) applySessionState(ctx context.Context, sessions []db.Session) error {
	return s.applySessionStateWithWrites(ctx, sessions, true)
}

func (s *Server) applySessionStateReadOnly(ctx context.Context, sessions []db.Session) error {
	return s.applySessionStateWithWrites(ctx, sessions, false)
}

func (s *Server) applySessionStateWithWrites(ctx context.Context, sessions []db.Session, write bool) error {
	conversations, err := s.conversationStateKeys(ctx)
	if err != nil {
		return err
	}
	return s.applySessionStateFor(ctx, sessions, conversations, write)
}

func (s *Server) applySessionStateFor(ctx context.Context, sessions []db.Session, conversations map[string]state.Key, write bool) error {
	if err := s.overlayPRWatchTasks(ctx, sessions, conversations); err != nil {
		return err
	}
	if err := s.sessions.WaitForRoutineCreation(ctx); err != nil {
		return err
	}
	overlayKeys := s.sessionOverlayKeys(sessions)
	routineSessions, err := s.stateDB.RoutineSessionsFor(ctx, overlayKeys)
	if err != nil {
		return err
	}
	factorySessions, err := s.stateDB.FactorySessionsFor(ctx, overlayKeys)
	if err != nil {
		return err
	}
	for i := range sessions {
		session := &sessions[i]
		// Stamp local host identity when an adapter didn't set it
		// (remote adapters stamp their own RemoteID/RemoteName). This
		// gives every local session a host badge of "This machine"
		// while keeping its bare platform key (AD-3/AD-7).
		if session.RemoteID == "" {
			session.RemoteID = "local"
			session.RemoteName = "This machine"
		}
		routineID := s.sessionAssociationID(routineSessions, session.Platform, session.ID)
		if !isRemotePlatformID(session.Platform) || routineID != "" {
			session.RoutineID = routineID
		}
		if session.RoutineID == "" && session.ParentID != "" {
			// A subagent of a routine run belongs to the routine too, like
			// factory attempts below.
			session.RoutineID = s.sessionAssociationID(routineSessions, session.Platform, session.ParentID)
		}
		session.FactoryAttemptID = s.sessionAssociationID(factorySessions, session.Platform, session.ID)
		if session.FactoryAttemptID == "" && session.ParentID != "" {
			// A subagent of an attempt session belongs to the attempt too, even
			// when its parent row is outside this list.
			session.FactoryAttemptID = s.sessionAssociationID(factorySessions, session.Platform, session.ParentID)
		}
	}
	return s.applyUserFlags(ctx, sessions, conversations, nil, write)
}

// applyNotifySessionState overlays user state without the full list's routine
// or Factory lookups.
func (s *Server) applyNotifySessionState(ctx context.Context, sessions []db.Session) error {
	conversations, err := s.conversationStateKeys(ctx)
	if err != nil {
		return err
	}
	if err := s.overlayPRWatchTasks(ctx, sessions, conversations); err != nil {
		return err
	}
	return s.applyUserFlags(ctx, sessions, conversations, nil, true)
}

// applyUserFlags sets each row's seen, pin, snooze and archive state from the
// flags stored for it, by the rules of sidebar.ApplyFlags. With write, it is
// the one place a read removes the archive of a session that resurfaced.
//
// It only sets the display flag for an archived project: the marker is left
// for handleProjects to auto-unarchive against the full project view.
//
// Notifications apply it to sidebar rows too: that read never writes, and for
// a local row it matches project archives without folding worktrees to their
// project. They pass the state platforms that read resolved, because an owner
// that disconnected since no longer resolves to the one its flags are stored
// under. Any other platform is resolved now.
func (s *Server) applyUserFlags(ctx context.Context, sessions []db.Session, conversations map[string]state.Key, statePlatforms map[string]string, write bool) error {
	// Notifications run this for nearly every session event: read the flags of
	// the listed sessions only, not of every session ever seen or archived.
	listed := newSidebarFlagKeys(conversations)
	for _, row := range sessions {
		key, ok := conversations[row.ID]
		if !ok {
			platform, resolved := statePlatforms[row.Platform]
			if !resolved {
				platform = s.sessionStatePlatform(row.Platform)
			}
			key = state.Key{Platform: platform, SessionID: row.ID}
		}
		listed.add(row, key)
	}
	flags, err := s.sidebarFlags(ctx, listed)
	if err != nil {
		return fmt.Errorf("reading session flags: %w", err)
	}
	for i, key := range listed.sessions {
		row := &sessions[i]
		applyStoredFlags(row, key, flags)
		archivedAt, archived := flags.Archived[key]
		if !archived {
			continue
		}
		if !s.shouldResurfaceSession(ctx, *row, archivedAt, flags.Mode) {
			row.Archived = true // Setup may hold a row its activity would resurface.
		} else if write {
			if err := s.stateDB.UnarchiveSession(ctx, key.Platform, key.SessionID); err != nil {
				return err
			}
		}
	}
	return nil
}
