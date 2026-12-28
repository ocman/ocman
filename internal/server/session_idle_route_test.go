package server

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/ocman/ocman/internal/autoapprove"
	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/hostsvc"
	"github.com/ocman/ocman/internal/module"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/state"
)

// Adapters report an ended turn under their platform kind, while the queue,
// shares and plugins know the session by its connection.
func TestSessionIdleReachesConnectionConsumers(t *testing.T) {
	s, reg := newSessionsTestServer(t)
	eventConnection(t, reg, "cnx_sibling", "local", "sibling")
	expected := eventConnection(t, reg, "cnx_expected", "local", "exact")
	id := eventCatalogueRow(t, s, "local", "exact")

	var got module.SessionIdle
	s.bus().OnSessionIdle(func(_ context.Context, e module.SessionIdle) { got = e })
	s.onSessionIdle("claudecode", id)
	if got.Platform != "claudecode" || got.Route != "cnx_expected" || got.SessionID != id {
		t.Fatalf("idle event = %+v", got)
	}

	if p, ok := s.adapterForSession(t.Context(), "claudecode", id); !ok || p != platforms.Platform(expected) {
		t.Fatalf("kind resolved to %v, %v", p, ok)
	}
	for _, scope := range []string{"r-gone:claudecode", "cnx_gone"} {
		if _, ok := s.adapterForSession(t.Context(), scope, id); ok {
			t.Fatalf("%s fell back to a local connection", scope)
		}
	}
}

// Messages queued under the kind are older than any queued for the
// connection, whichever name the idle edge carries.
func TestIdleDrainsOlderKindQueueBeforeConnectionQueue(t *testing.T) {
	for _, edge := range []string{"claudecode", "cnx_expected"} {
		t.Run(edge, func(t *testing.T) {
			s, reg := newSessionsTestServer(t)
			p := eventConnection(t, reg, "cnx_expected", "local", "exact")
			id := eventCatalogueRow(t, s, "local", "exact")
			var sent []string
			p.SendMessageFn = func(req platforms.SendMessageRequest) error {
				sent = append(sent, req.Message)
				return nil
			}
			p.SessionFn = func(id string) (*platforms.SessionDetail, error) {
				return &platforms.SessionDetail{Session: &db.Session{ID: id, Directory: "/project", Status: db.StatusDone}}, nil
			}
			// Stands in for the connection router, which delivers kind-scoped
			// sends to the session's connection.
			reg.Register(&fakePlatform{PlatformID: "claudecode", SendMessageFn: p.SendMessageFn, SessionFn: p.SessionFn})
			queue := func(rowID, platform string) {
				t.Helper()
				if err := s.stateDB.EnqueueMessage(t.Context(), state.QueuedMessage{ID: rowID, Platform: platform, SessionID: id, Text: rowID}); err != nil {
					t.Fatal(err)
				}
			}
			idle := func() {
				t.Helper()
				s.onSessionIdle(edge, id)
				if err := s.queueFlushWorker().Drain(t.Context()); err != nil {
					t.Fatal(err)
				}
			}
			queue("older", "claudecode")
			queue("newer", "cnx_expected")
			idle()
			idle()
			if !slices.Equal(sent, []string{"older", "newer"}) {
				t.Fatalf("sent = %v", sent)
			}

			queue("dead", "claudecode")
			if _, err := s.stateDB.SQL().Exec(`UPDATE queued_message SET blocked = 1 WHERE id = 'dead'`); err != nil {
				t.Fatal(err)
			}
			queue("healthy", "cnx_expected")
			idle()
			if !slices.Equal(sent, []string{"older", "newer", "healthy"}) {
				t.Fatalf("a dead letter held back the connection: %v", sent)
			}
			if n, err := s.stateDB.CountQueuedMessages(t.Context(), "claudecode", id); err != nil || n != 1 {
				t.Fatalf("dead letter lost: %d, %v", n, err)
			}
		})
	}
}

// Older messages under the kind change only which queue drains: a parked retry
// belongs to the connection and continues before any held message.
func TestParkedRetryContinuesBeforeOlderKindQueue(t *testing.T) {
	s, reg := newSessionsTestServer(t)
	p := eventConnection(t, reg, "cnx_expected", "local", "exact")
	id := eventCatalogueRow(t, s, "local", "exact")
	if err := s.stateDB.SetProjectSettings(t.Context(), "/src/foo", state.ProjectSettings{Models: []string{"a/x", "b/y"}}); err != nil {
		t.Fatal(err)
	}
	last := runningAssistant
	aborts := 0
	var sent, models []string
	p.AbortFn = func(platforms.AbortRequest) error { aborts++; return nil }
	p.SendMessageFn = func(req platforms.SendMessageRequest) error {
		sent, models = append(sent, req.Message), append(models, req.Model)
		return nil
	}
	p.SessionFn = func(id string) (*platforms.SessionDetail, error) {
		return &platforms.SessionDetail{Session: &db.Session{ID: id, Directory: "/src/foo", Status: db.StatusDone},
			Messages: []db.Message{{ID: "m1", Data: []byte(last)}}}, nil
	}
	reg.Register(&fakePlatform{PlatformID: "claudecode", SendMessageFn: p.SendMessageFn, SessionFn: p.SessionFn})
	if err := s.stateDB.EnqueueMessage(t.Context(), state.QueuedMessage{ID: "older", Platform: "claudecode", SessionID: id, Text: "older"}); err != nil {
		t.Fatal(err)
	}

	s.onSessionRetry("claudecode", id, autoapprove.SessionStatus{Type: "retry", ActionReason: "free_tier_limit"})
	if aborts != 1 {
		t.Fatalf("aborts = %d", aborts)
	}
	last = `{"role":"assistant","providerID":"a","error":{"name":"MessageAbortedError","data":{}}}`
	s.onSessionIdle("claudecode", id)
	if err := s.queueFlushWorker().Drain(t.Context()); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(sent, []string{continuationPrompt}) || !slices.Equal(models, []string{"b/y"}) {
		t.Fatalf("sent %q on %v", sent, models)
	}
	if n, err := s.stateDB.CountQueuedMessages(t.Context(), "claudecode", id); err != nil || n != 1 {
		t.Fatalf("held message left the queue: %d, %v", n, err)
	}
}

// The abort that parks a retry looks like a person's stop. When the switch to
// the next model then fails, plugins still learn the quota ended the turn,
// also when they name the session by its platform kind.
func TestFailedSwitchAfterParkedRetryIsAQuotaFailure(t *testing.T) {
	s, reg := newSessionsTestServer(t)
	p := eventConnection(t, reg, "cnx_expected", "local", "exact")
	id := eventCatalogueRow(t, s, "local", "exact")
	if err := s.stateDB.SetProjectSettings(t.Context(), "/src/foo", state.ProjectSettings{Models: []string{"a/x", "b/y"}}); err != nil {
		t.Fatal(err)
	}
	last := db.Message{ID: "m1", Data: []byte(runningAssistant)}
	p.AbortFn = func(platforms.AbortRequest) error { return nil }
	p.SendMessageFn = func(platforms.SendMessageRequest) error { return errors.New("refused") }
	p.SessionFn = func(id string) (*platforms.SessionDetail, error) {
		return &platforms.SessionDetail{Session: &db.Session{ID: id, Directory: "/src/foo", Status: db.StatusDone}, Messages: []db.Message{last}}, nil
	}
	s.onSessionRetry("claudecode", id, autoapprove.SessionStatus{Type: "retry", ActionReason: "free_tier_limit"})
	last.Data = []byte(`{"role":"assistant","providerID":"a","error":{"name":"MessageAbortedError","data":{}}}`)
	if held, quota := s.turnContinuation(t.Context(), "claudecode", id, last); !held || !quota {
		t.Fatalf("before the switch = %v %v", held, quota)
	}
	s.onSessionIdle("claudecode", id)
	if err := s.queueFlushWorker().Drain(t.Context()); err != nil {
		t.Fatal(err)
	}
	if held, quota := s.turnContinuation(t.Context(), "claudecode", id, last); held || !quota {
		t.Fatalf("after the refused switch = %v %v", held, quota)
	}
}

func TestSendRecoveryStartsTheSessionsConnection(t *testing.T) {
	s, reg := newSessionsTestServer(t)
	eventConnection(t, reg, "cnx_sibling", "local", "sibling")
	p := eventConnection(t, reg, "cnx_expected", "local", "exact")
	id := eventCatalogueRow(t, s, "local", "exact")
	host := &createPathHost{}
	s.hostRouter = hostsvc.NewRouter(host)
	p.SessionFn = func(id string) (*platforms.SessionDetail, error) {
		return &platforms.SessionDetail{Session: &db.Session{ID: id, Directory: "/project"}}, nil
	}
	for _, scope := range []string{"claudecode", "cnx_expected"} {
		host.ensured = ""
		if !s.relaunchOpencodeForSession(t.Context(), scope, id) || host.ensured != "cnx_expected" {
			t.Fatalf("%s started %q", scope, host.ensured)
		}
	}
}
