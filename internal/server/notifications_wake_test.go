package server

import (
	"context"
	"errors"
	"testing"
	"time"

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
		{name: "opencode idle", fire: func(s *Server) { s.autoapproveEngineDeps().BroadcastSessionIdle("opencode", "ses") }},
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

// TestPromptLeftForUserReachesRemoteHub covers an owner whose auto-approve
// leaves a permission for the user: the hub only hears about it through the
// remote change stream, so the owner must publish an invalidation for it.
func TestPromptLeftForUserReachesRemoteHub(t *testing.T) {
	s := testServer(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	attached := make(chan struct{})
	seen := make(chan string, 4)
	done := make(chan error, 1)
	go func() {
		done <- s.StreamRemoteSessionChanges(ctx, func(platform, id string, _ bool) error {
			if platform == "" && id == "" {
				close(attached)
				return nil
			}
			seen <- platform + "/" + id
			return nil
		})
	}()
	<-attached
	s.onPromptNeedsUser("fake", "ses", "other", "")
	select {
	case got := <-seen:
		if got != "fake/ses" {
			t.Fatalf("forwarded %q, want fake/ses", got)
		}
	case <-ctx.Done():
		t.Fatal("prompt left for the user was not published to the hub")
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
