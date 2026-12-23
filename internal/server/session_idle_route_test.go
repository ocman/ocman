package server

import (
	"context"
	"slices"
	"testing"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/hostsvc"
	"github.com/ocman/ocman/internal/module"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/state"
)

// Adapters report an ended turn under their platform kind, while the queue,
// shares and Factory know the session by its connection.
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

// The real Factory subscription, not only the event, uses the connection.
func TestSessionIdleNotifiesFactoryWithConnection(t *testing.T) {
	s, reg := newSessionsTestServer(t)
	eventConnection(t, reg, "cnx_expected", "local", "exact")
	id := eventCatalogueRow(t, s, "local", "exact")
	f := &factoryIdleNotifier{}
	useFactory(s, f)
	s.onSessionIdle("claudecode", id)
	if f.platform != "cnx_expected" || f.session != id {
		t.Fatalf("notified %q/%q", f.platform, f.session)
	}
}
