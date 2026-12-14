package server

import (
	"testing"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/notifications"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/state"
)

func wakeTestServer(t *testing.T) (*Server, *notifications.Module) {
	t.Helper()
	s := testServer(t)
	m := notifications.New(notifications.Deps{})
	s.notificationsMod.set(m)
	return s, m
}

func TestSessionEventsWakeWebPush(t *testing.T) {
	for _, tc := range []struct {
		name string
		fire func(platforms.SessionEventSink)
	}{
		{name: "status", fire: func(k platforms.SessionEventSink) { k.OnSessionStatus("platform", "ses", db.StatusBusy, 0) }},
		{name: "idle", fire: func(k platforms.SessionEventSink) { k.OnSessionIdle("platform", "ses") }},
		{name: "sidebar", fire: func(k platforms.SessionEventSink) { k.OnSidebarChanged("platform", "ses") }},
		{name: "background", fire: func(k platforms.SessionEventSink) { k.OnSessionBackgroundChanged("platform", "ses") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, m := wakeTestServer(t)
			called := 0
			record := func(string, string) { called++ }
			sink := s.notifyingSessionEventSink(platforms.SessionEventSink{
				OnSessionStatus:            func(string, string, db.SessionStatus, int64) { called++ },
				OnSessionIdle:              record,
				OnSidebarChanged:           record,
				OnSessionBackgroundChanged: record,
			})
			tc.fire(sink)
			if called != 1 {
				t.Fatalf("original callback ran %d times, want 1", called)
			}
			if !m.WakePending() {
				t.Fatal("session event did not wake Web Push")
			}
		})
	}
}

func TestSessionEventSinkWithoutCallbacksStillWakes(t *testing.T) {
	s, m := wakeTestServer(t)
	sink := s.notifyingSessionEventSink(platforms.SessionEventSink{})
	sink.OnSessionStatus("platform", "ses", db.StatusWaiting, 0)
	sink.OnSidebarChanged("platform", "ses")
	if !m.WakePending() {
		t.Fatal("wrapped empty sink did not wake Web Push")
	}
}

func TestServerSessionEventSinkWakesWebPush(t *testing.T) {
	s, m := wakeTestServer(t)
	// An empty session ID makes the server's own handler a no-op.
	s.sessionEventSink().OnSessionStatus("platform", "", db.StatusBusy, 0)
	if !m.WakePending() {
		t.Fatal("server session event sink is not wrapped")
	}
}

func TestPromptHooksWakeWebPush(t *testing.T) {
	for _, tc := range []struct {
		name string
		fire func(*Server)
	}{
		{name: "permission asked", fire: func(s *Server) {
			s.notifyPermissionInbox(state.InboxPermission{Platform: "platform", SessionID: "ses", PermissionID: "perm"})
		}},
		{name: "prompt left for user", fire: func(s *Server) { s.onPromptNeedsUser("platform", "ses", "other", "") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, m := wakeTestServer(t)
			tc.fire(s)
			if !m.WakePending() {
				t.Fatal("prompt hook did not wake Web Push")
			}
		})
	}
}
