package server

import (
	"context"
	"fmt"
	"net/url"
	"path"
	"strings"
	"time"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/notifications"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/state"
)

func (s *Server) notificationsModule() *notifications.Module {
	return s.notificationsMod.get(func() *notifications.Module {
		return notifications.New(notifications.Deps{
			Store: s.stateDB, Snapshot: s.pushSnapshot, Forget: s.pushCompletions.forget, Relevant: s.pushRelevant,
			SessionsRead: func() map[string]bool { return s.pushSessionsRead },
		})
	})
}

// wakeNotifications asks the Web Push snapshot to run soon after session
// state that can raise a notification changed. Its backstop still covers
// changes no event reports.
func (s *Server) wakeNotifications() {
	s.notificationsModule().Wake()
}

// notifyingSessionEventSink wakes Web Push on every lifecycle callback that
// can change a session's notification state, after the original one ran. The
// session's list row may not show the change yet, so its kept read is dropped.
func (s *Server) notifyingSessionEventSink(sink platforms.SessionEventSink) platforms.SessionEventSink {
	changed := func(session string) {
		s.pushCompletions.forgetSession(session)
		s.wakeNotifications()
	}
	wrap := func(f func(string, string)) func(string, string) {
		return func(platform, session string) {
			if f != nil {
				f(platform, session)
			}
			changed(session)
		}
	}
	status := sink.OnSessionStatus
	sink.OnSessionStatus = func(platform, session string, st db.SessionStatus, resetsAt int64) {
		if status != nil {
			status(platform, session, st, resetsAt)
		}
		changed(session)
	}
	sink.OnSessionIdle = wrap(sink.OnSessionIdle)
	sink.OnSidebarChanged = wrap(sink.OnSidebarChanged)
	sink.OnSessionBackgroundChanged = wrap(sink.OnSessionBackgroundChanged)
	return sink
}

// PermissionNotificationDeferred is wired into the owner's authenticated RPC
// server, so the hub never guesses the remote judge's state.
func (s *Server) PermissionNotificationDeferred(session, request string) bool {
	return s.aaSvc().DeferPermissionNotification(session, request)
}

// Reuse the notification projection: it already folds child prompts into
// visible parents, suppresses autoapproved permissions and routes remote owners.
func (s *Server) pushSnapshot(ctx context.Context) ([]notifications.Candidate, error) {
	return s.readPushCandidates(ctx, nil)
}

func (s *Server) pushRelevant(ctx context.Context, due map[string]bool) (map[string]bool, error) {
	if len(due) == 0 {
		return nil, nil
	}
	candidates, err := s.readPushCandidates(ctx, due)
	if err != nil {
		return nil, err
	}
	relevant := make(map[string]bool, len(candidates))
	for _, c := range candidates {
		relevant[c.Key] = true
	}
	return relevant, nil
}

func (s *Server) readPushCandidates(ctx context.Context, due map[string]bool) (candidates []notifications.Candidate, err error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	phase, started := "session-rows", time.Now()
	defer func() {
		if err != nil {
			err = fmt.Errorf("web push snapshot phase=%s elapsed=%s: %w", phase, time.Since(started), err)
		}
	}()
	owners := map[platforms.ID]platforms.Platform{}
	if due == nil && s.registry != nil {
		for _, entry := range s.registry.Entries() {
			owners[entry.Key] = entry.Platform
		}
	}
	var all []db.Session
	if s.supportsSidebar() {
		all, err = s.notificationSidebarRows(ctx, platforms.SidebarQuery{Since: time.Now().Add(-7 * 24 * time.Hour).UnixMilli(), Limit: 500}, true)
	} else {
		all, err = s.fanOutSessionsResult(ctx, "", time.Now().Add(-7*24*time.Hour).UnixMilli(), nil)
		if err == nil {
			all = sortAndLimitSessions(all, 500)
			err = s.applyNotifySessionState(ctx, all)
		}
	}
	if err != nil {
		return nil, err
	}
	phase, started = "notification-entries", time.Now()
	all = sortAndLimitSessions(all, 500)
	entries, err := s.notificationEntriesForSessions(ctx, all, true, true)
	if err != nil {
		return nil, err
	}
	var settings notifications.BadgeSettings
	if due == nil {
		phase, started = "badge-settings", time.Now()
		settings, err = s.notificationsModule().BadgeSettings(ctx)
		if err != nil {
			return nil, err
		}
	}
	versions := map[state.Key]completionVersion{}
	if due == nil {
		s.pushCompletions.retain(all)
		for i := range all {
			versions[state.Key{Platform: all[i].Platform, SessionID: all[i].ID}] = completionVersionOf(&all[i])
		}
	}
	var out []notifications.Candidate
	for _, entry := range entries {
		id := entry.ID
		if id == "" {
			continue
		}
		tag := pushTag(entry.platform, id)
		var target string
		if due == nil {
			target = "/session/" + url.PathEscape(id) + "?platform=" + url.QueryEscape(entry.platform) + "&notification=1"
		}
		add := func(key, kind, action string) {
			key = tag + ":" + key
			if due != nil {
				if due[key] {
					out = append(out, notifications.Candidate{Key: key})
				}
				return
			}
			title, body := notificationText(entry.Title, entry.Directory, action)
			out = append(out, notifications.Candidate{Key: key, Notification: notifications.Notification{
				Title: title, Body: body, URL: target, Tag: tag + ":" + kind, Kind: kind,
			}})
		}
		if entry.PendingPermission || entry.PendingQuestion {
			for index, refs := range []*[]notifyPrompt{entry.Permissions, entry.Questions} {
				if refs != nil {
					for _, ref := range *refs {
						action := "Permission needed"
						if index == 1 {
							action = "Answer needed"
						}
						add(ref.SessionID+":"+ref.RequestID, "prompt", action)
					}
				}
			}
			continue // A prompt takes precedence over terminal status.
		}
		if entry.Seen || entry.SuppressTerminal || (entry.Status != db.StatusWaiting && entry.Status != db.StatusError && entry.Status != db.StatusDone) {
			continue
		}
		// The strict sidebar and prompt projection above still runs on the
		// same page. Only read lifecycle if a completion for this owner and
		// session is due. Don't parse persisted keys: IDs can contain colons.
		if due != nil && !hasPushKeyPrefix(due, tag+":completed:") {
			continue
		}
		// Message identity survives seen/title changes and repeated idle edges.
		if s.registry == nil {
			continue
		}
		adapter, ok := s.registry.Get(platforms.ID(entry.platform))
		if !ok {
			continue
		}
		reader, ok := adapter.(platforms.LifecycleReader)
		if !ok {
			continue
		}
		phase, started = "lifecycle", time.Now()
		var life *platforms.SessionLifecycle
		if due == nil {
			life, err = s.pushCompletions.read(ctx, reader, versions[state.Key{Platform: entry.platform, SessionID: entry.ID}])
		} else {
			life, err = reader.SessionLifecycle(ctx, entry.executionID)
		}
		if err != nil {
			return nil, fmt.Errorf("reading notification lifecycle for %s/%s: %w", entry.platform, entry.ID, err)
		}
		if life == nil {
			return nil, fmt.Errorf("missing notification lifecycle for %s/%s", entry.platform, entry.ID)
		}
		if !pushableCompletion(life) {
			continue
		}
		action := "Finished"
		if life.Status == db.StatusError {
			action = "Failed"
		}
		add("completed:"+life.LatestMessageID, "completed", action)
	}
	if due != nil {
		return out, nil // Delivery already has the payload and its badge.
	}
	attention := false
	for _, entry := range entries {
		// Match useNotifyData's attention filter; done envelopes only trigger alerts.
		if settings.Sessions && (entry.PendingPermission || entry.PendingQuestion || (!entry.Seen && !entry.SuppressTerminal &&
			(entry.Status == db.StatusWaiting || entry.Status == db.StatusError || entry.Status == db.StatusInterrupted))) {
			attention = true
			break
		}
	}
	inboxAttention := false
	if settings.Primary || settings.Factory || settings.Routines {
		phase, started = "inbox-badge", time.Now()
		inboxAttention, err = s.inboxModule().BadgeAttention(ctx, map[string]bool{
			state.InboxGeneral: settings.Primary, state.InboxFactory: settings.Factory, state.InboxRoutine: settings.Routines,
		})
		if err != nil {
			return nil, err
		}
	}
	for i := range out {
		out[i].Notification.Badge = attention || inboxAttention
	}
	s.pushSessionsRead = make(map[string]bool, len(all))
	for i := range all {
		// An owner that left or reconnected may have been read incompletely.
		// A reconnect registers a new adapter under the same key.
		id := platforms.ID(all[i].Platform)
		if now, ok := s.registry.Get(id); ok && now == owners[id] {
			s.pushSessionsRead[pushTag(all[i].Platform, all[i].ID)] = true
		}
	}
	return out, nil
}

// pushTag identifies a session's alerts; each alert's tag adds its kind.
func pushTag(platform, id string) string { return "ocman:" + platform + ":" + id }

func hasPushKeyPrefix(keys map[string]bool, prefix string) bool {
	for key := range keys {
		if strings.HasPrefix(key, prefix) {
			return true
		}
	}
	return false
}

func notificationText(title, directory, action string) (string, string) {
	title = strings.Join(strings.Fields(title), " ")
	if title == "" {
		title = "Untitled session"
	}
	if chars := []rune(title); len(chars) > 160 {
		title = string(chars[:160]) + "…"
	}
	project := path.Base(strings.ReplaceAll(directory, `\`, "/"))
	if project == "." || project == "/" {
		return title, action
	}
	if chars := []rune(project); len(chars) > 80 {
		project = string(chars[:80]) + "…"
	}
	return title, action + " · " + project
}
