package server

import (
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/ocman/ocman/internal/db"
	internalmcp "github.com/ocman/ocman/internal/mcp"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/sessionhandoff"
)

func TestMCPSendSessionMessage(t *testing.T) {
	for _, platform := range []string{"opencode", "claudecode", "r-machine:opencode"} {
		t.Run(platform, func(t *testing.T) {
			srv, reg := newSessionsTestServer(t)
			var sent platforms.SendMessageRequest
			sendErr := error(nil)
			reg.Register(&fakePlatform{PlatformID: platform, SessionFn: func(id string) (*platforms.SessionDetail, error) {
				if id != "recipient" {
					return nil, platforms.ErrNotFound
				}
				return &platforms.SessionDetail{Session: &db.Session{ID: id, Directory: "/repo", Status: "busy"}, TotalMessages: 1, DefaultModel: "p/current"}, nil
			}, SendMessageFn: func(req platforms.SendMessageRequest) error { sent = req; return sendErr }})
			svc := sessionMCPService{srv}
			postQueuedMessage(t, srv, platform, "recipient", "held message")
			for _, scope := range []string{platform, ""} {
				got, err := svc.SendSessionMessage(t.Context(), scope, "recipient", "Continue the review")
				if err != nil || got != (internalmcp.SentSession{Platform: platform, SessionID: "recipient", Sent: true}) {
					t.Fatalf("send = %#v, %v", got, err)
				}
				if sent.SessionID != "recipient" || sent.Message != wantMCPAgentMessage("Continue the review") || sent.Model != "" || sent.Delivery != "" || sent.Agent != "" || !sent.Automatic {
					t.Fatalf("sent = %#v", sent)
				}
			}
			queued, err := srv.stateDB.ListQueuedMessages(t.Context(), platform, "recipient")
			if err != nil || len(queued) != 1 || queued[0].Text != "held message" {
				t.Fatalf("held queue changed: %#v, %v", queued, err)
			}
			for _, scope := range []string{platform, "", "r-disconnected:opencode"} {
				sent = platforms.SendMessageRequest{}
				if _, err := svc.SendSessionMessage(t.Context(), scope, "missing", "go"); !errors.Is(err, platforms.ErrNotFound) || sent.SessionID != "" {
					t.Fatalf("scope %q: err = %v, sent = %#v", scope, err, sent)
				}
			}
			if _, err := svc.SendSessionMessage(t.Context(), "r-disconnected:opencode", "recipient", "go"); !errors.Is(err, platforms.ErrNotFound) || sent.SessionID != "" {
				t.Fatalf("disconnected owner fell back locally: err = %v, sent = %#v", err, sent)
			}
			sendErr = errors.New("delivery failed")
			if got, err := svc.SendSessionMessage(t.Context(), platform, "recipient", "go"); !errors.Is(err, sendErr) || got.Sent {
				t.Fatalf("failed send = %#v, %v", got, err)
			}
		})
	}
}

func wantMCPAgentMessage(prompt string) string {
	return "<agent-message from=\"ocman.sessions\">\n" +
		"[Agent message] Sent by an agent through ocman.sessions, not the user. The message follows:\n" +
		prompt + "\n</agent-message>"
}

func TestMCPSendSessionCanonicalReference(t *testing.T) {
	srv, local, _ := identityHTTPFixture(t)
	local.SendMessageFn = func(platforms.SendMessageRequest) error {
		t.Fatal("canonical remote send reached local adapter")
		return nil
	}
	id := "ocm_" + uuid.NewString()
	native := &taskIdentityPlatform{fakePlatform: &fakePlatform{PlatformID: "r-remote:test"}, info: platforms.SessionIdentity{ID: id, OwnerID: "remote", Platform: "test", SourceKey: "source", Origin: "external", CreationState: "ready"}}
	var sent platforms.SendMessageRequest
	native.SessionFn = func(id string) (*platforms.SessionDetail, error) {
		return &platforms.SessionDetail{Session: &db.Session{ID: id, Directory: "/repo"}, TotalMessages: 1}, nil
	}
	native.SendMessageFn = func(req platforms.SendMessageRequest) error { sent = req; return nil }
	srv.registry.Register(native)
	srv.registry.RememberSessions("r-remote:test", []db.Session{{ID: id}})
	got, err := (sessionMCPService{srv}).SendSessionMessage(t.Context(), "", id, "go")
	if err != nil || !got.Sent || got.Platform != "r-remote:test" || got.SessionID != id || sent.SessionID != id {
		t.Fatalf("canonical reference = %#v, %v, sent = %#v", got, err, sent)
	}
	sent = platforms.SendMessageRequest{}
	if _, err := (sessionMCPService{srv}).SendSessionMessage(t.Context(), "wrong-platform", id, "go"); err == nil || sent.SessionID != "" {
		t.Fatalf("mismatched canonical scope = %v, sent = %#v", err, sent)
	}
}

func TestMCPSendSessionAmbiguous(t *testing.T) {
	srv, reg := newSessionsTestServer(t)
	for _, id := range []string{"a", "b"} {
		reg.Register(&fakePlatform{PlatformID: id, SessionFn: func(id string) (*platforms.SessionDetail, error) {
			return &platforms.SessionDetail{Session: &db.Session{ID: id}}, nil
		}, SendMessageFn: func(platforms.SendMessageRequest) error {
			t.Fatal("ambiguous send reached an adapter")
			return nil
		}})
	}
	var ambiguous internalmcp.AmbiguousSessionError
	if _, err := (sessionMCPService{srv}).SendSessionMessage(t.Context(), "", "duplicate", "go"); !errors.As(err, &ambiguous) {
		t.Fatalf("ambiguous send = %v", err)
	}
}

func TestMCPSendSessionLookupFailure(t *testing.T) {
	for _, detail := range []*platforms.SessionDetail{nil, {}} {
		srv, reg := newSessionsTestServer(t)
		lookupErr := error(nil)
		reg.Register(&fakePlatform{PlatformID: "p", SessionFn: func(string) (*platforms.SessionDetail, error) { return detail, lookupErr }})
		svc := sessionMCPService{srv}
		if _, err := svc.SendSessionMessage(t.Context(), "p", "x", "go"); !errors.Is(err, platforms.ErrNotFound) {
			t.Fatalf("nil session = %v", err)
		}
		lookupErr = platforms.ErrPlatformUnreachable
		if _, err := svc.SendSessionMessage(t.Context(), "p", "x", "go"); !errors.Is(err, lookupErr) {
			t.Fatalf("lookup failure = %v", err)
		}
	}
}

func TestMCPSendRoutesSwitchedConversationToActiveBinding(t *testing.T) {
	srv, _ := newSessionsTestServer(t)
	const root = "ocm_00000000-0000-4000-8000-000000000001"
	const binding = "ocm_00000000-0000-4000-8000-000000000002"
	if _, err := srv.stateDB.SQL().Exec(`INSERT INTO session_segment(root,seq,binding,platform,start_count,end_count,pending) VALUES(?,0,?,'old',0,1,''),(?,1,?,'test',0,NULL,'history')`, root, root, root, binding); err != nil {
		t.Fatal(err)
	}
	svc := sessionMCPService{srv}
	for _, scope := range []string{"", "old", "test"} {
		ctx, platform, id, public, release, err := svc.activeBinding(t.Context(), scope, root)
		release()
		if err != nil || platform != "test" || id != binding || public != root || sessionhandoff.Current(ctx).Pending != "history" {
			t.Fatalf("scope %q: %s %s %s %v", scope, platform, id, public, err)
		}
	}
	for _, tc := range []struct{ scope, id string }{{"r-remote:old", root}, {"test", binding}} {
		if _, _, _, _, release, err := svc.activeBinding(t.Context(), tc.scope, tc.id); !errors.Is(err, platforms.ErrNotFound) {
			release()
			t.Fatalf("%+v was not refused: %v", tc, err)
		}
	}
	unlock, _ := srv.handoffModule().Lock(root)
	if _, _, _, _, release, err := svc.activeBinding(t.Context(), "", root); !errors.Is(err, errSessionMutationInProgress) {
		release()
		t.Fatalf("concurrent switch not refused: %v", err)
	}
	unlock()
	if _, platform, id, public, release, err := svc.activeBinding(t.Context(), "opencode", "ocm_00000000-0000-4000-8000-000000000009"); err != nil || platform != "opencode" || public != "" || id == "" {
		t.Fatalf("plain session rerouted: %s %s %s %v", platform, id, public, err)
	} else {
		release()
	}
}
