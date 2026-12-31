package server

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/ocman/ocman/internal/db"
	internalmcp "github.com/ocman/ocman/internal/mcp"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/sessioncatalog"
	"github.com/ocman/ocman/internal/state"
)

// queueRecipient is a session whose turn state a test can change.
type queueRecipient struct {
	*fakePlatform
	status    db.SessionStatus
	role      string // of the latest message; empty means none
	readOnly  bool
	external  bool
	sent      []string
	native    []platforms.NativeQueuedMessage
	nativeErr error
}

func (r *queueRecipient) SessionLifecycle(context.Context, string) (*platforms.SessionLifecycle, error) {
	l := &platforms.SessionLifecycle{Status: r.status, LatestMessageRole: r.role, ReadOnly: r.readOnly, External: r.external}
	if r.role != "" {
		l.LatestMessageID, l.LatestMessageCreated = "m1", 1
	}
	return l, nil
}

func (r *queueRecipient) NativeQueued(context.Context, string) ([]platforms.NativeQueuedMessage, error) {
	return r.native, r.nativeErr
}

func (*queueRecipient) CancelNativeQueued(context.Context, platforms.CancelNativeQueuedRequest) error {
	return errors.New("must not cancel native messages")
}

func newQueueRecipient(t *testing.T, platform string) (*Server, *queueRecipient) {
	t.Helper()
	srv, reg := newSessionsTestServer(t)
	r := &queueRecipient{status: db.StatusBusy, role: "assistant"}
	r.fakePlatform = &fakePlatform{PlatformID: platform, SessionFn: func(id string) (*platforms.SessionDetail, error) {
		if id != "recipient" {
			return nil, platforms.ErrNotFound
		}
		return &platforms.SessionDetail{Session: &db.Session{ID: id, Directory: "/repo", Status: r.status}, TotalMessages: 1}, nil
	}, SendMessageFn: func(req platforms.SendMessageRequest) error { r.sent = append(r.sent, req.Message); return nil }}
	reg.Register(r)
	return srv, r
}

func TestMCPQueueHoldsUntilTurnEnds(t *testing.T) {
	for _, platform := range []string{"claudecode", "r-machine:claudecode"} {
		t.Run(platform, func(t *testing.T) {
			srv, r := newQueueRecipient(t, platform)
			r.nativeErr = platforms.ErrUnsupported // ocman holds everything
			svc := sessionMCPService{srv}
			postQueuedMessage(t, srv, platform, "recipient", "the user's")
			got, err := svc.QueueSessionMessage(t.Context(), nil, "", "recipient", "Continue")
			if err != nil || got.Sent || !got.Queued || got.MessageID == "" || got.Platform != platform || got.SessionID != "recipient" || len(r.sent) != 0 {
				t.Fatalf("queue = %+v, %v, sent %v", got, err, r.sent)
			}
			list, err := svc.HeldSessionMessages(t.Context(), nil, platform, "recipient")
			if err != nil || list.Incomplete || len(list.Messages) != 2 {
				t.Fatalf("list = %+v, %v", list, err)
			}
			if user := list.Messages[0]; user.Text != "the user's" || user.Source != "other" || user.Cancellable {
				t.Fatalf("user's row = %+v", user)
			}
			if own := list.Messages[1]; own.ID != got.MessageID || own.Text != "Continue" || own.Source != "agent" || !own.Cancellable {
				t.Fatalf("agent row = %+v", own)
			}
			if _, err := svc.CancelHeldMessage(t.Context(), nil, platform, "recipient", list.Messages[0].ID); !errors.Is(err, internalmcp.ErrHeldByOther) {
				t.Fatalf("cancelling the user's message = %v", err)
			}
			// Each idle edge delivers one, the user's first, the agent's in its envelope.
			for range 2 {
				srv.onSessionIdle(platform, "recipient")
				if err := srv.queueFlushWorker().Drain(t.Context()); err != nil {
					t.Fatal(err)
				}
			}
			if len(r.sent) != 2 || r.sent[0] != "the user's" || r.sent[1] != wantMCPAgentMessage("Continue") {
				t.Fatalf("delivered %q", r.sent)
			}
			if _, err := svc.CancelHeldMessage(t.Context(), nil, platform, "recipient", got.MessageID); !errors.Is(err, internalmcp.ErrNotHeld) {
				t.Fatalf("cancelling a delivered message = %v", err)
			}
		})
	}
}

func TestMCPQueueDeliversToIdleRecipient(t *testing.T) {
	srv, r := newQueueRecipient(t, "claudecode")
	r.status = db.StatusDone
	got, err := (sessionMCPService{srv}).QueueSessionMessage(t.Context(), nil, "", "recipient", "go")
	if err != nil || got != (internalmcp.QueuedSession{Platform: "claudecode", SessionID: "recipient", Sent: true}) || len(r.sent) != 1 || r.sent[0] != wantMCPAgentMessage("go") {
		t.Fatalf("queue = %+v, %v, sent %q", got, err, r.sent)
	}
}

// Status can read idle right after a direct send, before the turn shows up.
func TestMCPQueueHoldsBehindUnansweredMessage(t *testing.T) {
	srv, r := newQueueRecipient(t, "claudecode")
	r.status, r.role = db.StatusDone, "user"
	svc := sessionMCPService{srv}
	got, err := svc.QueueSessionMessage(t.Context(), nil, "", "recipient", "go")
	if err != nil || !got.Queued || len(r.sent) != 0 {
		t.Fatalf("queue = %+v, %v, sent %q", got, err, r.sent)
	}
	if out, err := svc.CancelHeldMessage(t.Context(), nil, "", "recipient", got.MessageID); err != nil || !out.Cancelled || out.MessageID != got.MessageID {
		t.Fatalf("cancel = %+v, %v", out, err)
	}
	if rows, err := srv.stateDB.ListQueuedMessages(t.Context(), "claudecode", "recipient"); err != nil || len(rows) != 0 {
		t.Fatalf("rows = %+v, %v", rows, err)
	}
}

// The recovery sweep skips archived sessions, so a prompt held for one must
// bring it back or it is never delivered.
func TestMCPQueueResurfacesArchivedRecipient(t *testing.T) {
	srv, r := newQueueRecipient(t, "claudecode")
	r.status, r.role = db.StatusDone, "user"
	r.nativeErr = platforms.ErrUnsupported
	if err := srv.stateDB.ArchiveSession(t.Context(), "claudecode", "recipient", 1); err != nil {
		t.Fatal(err)
	}
	got, err := (sessionMCPService{srv}).QueueSessionMessage(t.Context(), nil, "", "recipient", "go")
	if err != nil || !got.Queued {
		t.Fatalf("queue = %+v, %v", got, err)
	}
	srv.queueSvc().Sweep(t.Context())
	if len(r.sent) != 1 || r.sent[0] != wantMCPAgentMessage("go") {
		t.Fatalf("sweep delivered %q", r.sent)
	}
}

func TestMCPQueueRefusals(t *testing.T) {
	srv, r := newQueueRecipient(t, "claudecode")
	svc := sessionMCPService{srv}
	all := func(ctx context.Context, caller *internalmcp.SessionCaller, platform, id string) []error {
		_, send := svc.QueueSessionMessage(ctx, caller, platform, id, "go")
		_, list := svc.HeldSessionMessages(ctx, caller, platform, id)
		_, cancel := svc.CancelHeldMessage(ctx, caller, platform, id, "q_1")
		return []error{send, list, cancel}
	}
	for _, tc := range []struct{ platform, id string }{{"r-disconnected:claudecode", "recipient"}, {"", "missing"}} {
		for i, err := range all(t.Context(), nil, tc.platform, tc.id) {
			if !errors.Is(err, platforms.ErrNotFound) {
				t.Errorf("%+v action %d = %v", tc, i, err)
			}
		}
	}
	for i, err := range all(t.Context(), &internalmcp.SessionCaller{Kind: "claudecode", SessionID: "unknown"}, "", "recipient") {
		if !errors.Is(err, internalmcp.ErrCallerPending) && !errors.Is(err, internalmcp.ErrCallerUnverified) {
			t.Errorf("unverified caller, action %d = %v", i, err)
		}
	}
	r.readOnly = true
	if _, err := svc.QueueSessionMessage(t.Context(), nil, "", "recipient", "go"); !errors.Is(err, internalmcp.ErrSessionReadOnly) {
		t.Errorf("read-only = %v", err)
	}
	if rows, err := srv.stateDB.ListQueuedMessages(t.Context(), "claudecode", "recipient"); err != nil || len(rows) != 0 || len(r.sent) != 0 {
		t.Fatalf("refused prompt was kept: %+v, %v, sent %q", rows, err, r.sent)
	}
}

// Only the user may continue a session that was started outside ocman.
func TestMCPNeverContinuesAnExternalSession(t *testing.T) {
	for _, platform := range []string{"grok", "r-machine:grok"} {
		t.Run(platform, func(t *testing.T) {
			srv, r := newQueueRecipient(t, platform)
			r.status, r.external, r.nativeErr = db.StatusDone, true, platforms.ErrUnsupported
			svc := sessionMCPService{srv}
			if _, err := svc.QueueSessionMessage(t.Context(), nil, "", "recipient", "go"); !errors.Is(err, platforms.ErrUserMustContinue) {
				t.Errorf("queue = %v", err)
			}
			if _, err := svc.SendSessionMessage(t.Context(), "", "recipient", "go"); !errors.Is(err, platforms.ErrUserMustContinue) {
				t.Errorf("send = %v", err)
			}
			rows, err := srv.stateDB.ListQueuedMessages(t.Context(), platform, "recipient")
			if err != nil || len(rows) != 0 || len(r.sent) != 0 {
				t.Fatalf("held %+v, %v, sent %q", rows, err, r.sent)
			}
			// The message the user queues is theirs, so it continues the session.
			postQueuedMessage(t, srv, platform, "recipient", "mine")
			srv.queueSvc().Sweep(t.Context())
			if len(r.sent) != 1 || r.sent[0] != "mine" {
				t.Fatalf("sent %q", r.sent)
			}
		})
	}
}

// The platform's own queue records no sender, so its messages count as the user's.
func TestMCPQueueNativeMessages(t *testing.T) {
	srv, r := newQueueRecipient(t, "opencode")
	r.native = []platforms.NativeQueuedMessage{{ID: "msg_1", Text: strings.Repeat("é", queuedPreviewRunes+1)}}
	svc := sessionMCPService{srv}
	list, err := svc.HeldSessionMessages(t.Context(), nil, "", "recipient")
	if err != nil || len(list.Messages) != 1 || list.Messages[0].Cancellable || list.Messages[0].Text != strings.Repeat("é", queuedPreviewRunes)+"…" {
		t.Fatalf("list = %+v, %v", list, err)
	}
	if _, err := svc.CancelHeldMessage(t.Context(), nil, "", "recipient", "msg_1"); !errors.Is(err, internalmcp.ErrHeldByOther) {
		t.Fatalf("cancel native = %v", err)
	}
	r.nativeErr = errors.New("unreachable")
	if list, err = svc.HeldSessionMessages(t.Context(), nil, "", "recipient"); err != nil || !list.Incomplete || list.Messages == nil {
		t.Fatalf("unreadable native queue = %+v, %v", list, err)
	}
	if _, err := svc.CancelHeldMessage(t.Context(), nil, "", "recipient", "msg_1"); !errors.Is(err, internalmcp.ErrHeldUnknown) {
		t.Fatalf("cancel with unreadable queue = %v", err)
	}
}

// holdUserMessage gives a session a backlog, so nothing is delivered at once.
func holdUserMessage(t *testing.T, srv *Server, id string) {
	t.Helper()
	if err := srv.stateDB.EnqueueMessage(t.Context(), state.QueuedMessage{ID: "q_user", Platform: "cnx_work", SessionID: id, Text: "the user's"}); err != nil {
		t.Fatal(err)
	}
}

func TestMCPCancelIsLimitedToTheVerifiedCaller(t *testing.T) {
	srv, _, id := namedMCPSessionFixture(t)
	holdUserMessage(t, srv, id)
	catalogue, err := sessioncatalog.New(srv.stateDB)
	if err != nil {
		t.Fatal(err)
	}
	source := sessioncatalog.Source{OwnerID: "owner", Platform: "test", SourceKey: "source"}
	if _, err := catalogue.Reconcile(t.Context(), source, []sessioncatalog.NativeSession{{ID: "native", Directory: "/repo"}, {ID: "other", Directory: "/repo"}}); err != nil {
		t.Fatal(err)
	}
	svc := sessionMCPService{srv}
	caller, stranger := &internalmcp.SessionCaller{Kind: "test", SessionID: "native"}, &internalmcp.SessionCaller{Kind: "test", SessionID: "other"}
	got, err := svc.QueueSessionMessage(t.Context(), caller, "", id, "after this turn")
	if err != nil || !got.Queued {
		t.Fatalf("queue = %+v, %v", got, err)
	}
	for _, other := range []*internalmcp.SessionCaller{stranger, nil} {
		list, err := svc.HeldSessionMessages(t.Context(), other, "", id)
		if err != nil || len(list.Messages) != 2 || list.Messages[1].Cancellable || list.Messages[1].Source != "agent" {
			t.Fatalf("%+v list = %+v, %v", other, list, err)
		}
		if _, err := svc.CancelHeldMessage(t.Context(), other, "", id, got.MessageID); !errors.Is(err, internalmcp.ErrHeldByOther) {
			t.Fatalf("%+v cancel = %v", other, err)
		}
	}
	// The browser never learns who queued a message.
	views, err := srv.queueModule().Queued(t.Context(), got.Platform, id)
	if payload, _ := json.Marshal(views); err != nil || strings.Contains(string(payload), "mcp:") {
		t.Fatalf("browser payload = %s, %v", payload, err)
	}
	if out, err := svc.CancelHeldMessage(t.Context(), caller, "", id, got.MessageID); err != nil || !out.Cancelled || out.SessionID != id {
		t.Fatalf("own cancel = %+v, %v", out, err)
	}
}

func TestMCPQueueFollowsSwitchedConversation(t *testing.T) {
	srv, _, binding := namedMCPSessionFixture(t)
	holdUserMessage(t, srv, binding)
	const root = "ocm_00000000-0000-4000-8000-000000000001"
	if _, err := srv.stateDB.SQL().Exec(`INSERT INTO session_segment(root,seq,binding,platform,start_count,end_count,pending) VALUES(?,0,?,'old',0,1,''),(?,1,?,'cnx_work',0,NULL,'history')`, root, root, root, binding); err != nil {
		t.Fatal(err)
	}
	svc := sessionMCPService{srv}
	if _, err := svc.QueueSessionMessage(t.Context(), nil, "", root, "go"); !errors.Is(err, internalmcp.ErrQueueAfterSwitch) {
		t.Fatalf("before the switch brief was delivered = %v", err)
	}
	if _, err := srv.stateDB.SQL().Exec(`UPDATE session_segment SET pending=''`); err != nil {
		t.Fatal(err)
	}
	got, err := svc.QueueSessionMessage(t.Context(), nil, "", root, "go")
	if err != nil || !got.Queued || got.SessionID != root || got.Platform != "cnx_work" {
		t.Fatalf("queue = %+v, %v", got, err)
	}
	if rows, err := srv.stateDB.ListQueuedMessages(t.Context(), "cnx_work", binding); err != nil || len(rows) != 2 {
		t.Fatalf("active execution holds %+v, %v", rows, err)
	}
	// Archive state lives under the conversation's original identity.
	archived := func() bool {
		t.Helper()
		keys, err := srv.stateDB.ArchivedSessions(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		return len(keys) != 0
	}
	if err := srv.stateDB.ArchiveSession(t.Context(), "old", root, 1); err != nil || !archived() {
		t.Fatal(err)
	}
	if _, err := svc.QueueSessionMessage(t.Context(), nil, "", root, "again"); err != nil || archived() {
		t.Fatalf("queued to an archived conversation: %v, still archived %v", err, archived())
	}
	list, err := svc.HeldSessionMessages(t.Context(), nil, "", root)
	if err != nil || list.SessionID != root || len(list.Messages) != 3 {
		t.Fatalf("list = %+v, %v", list, err)
	}
	if _, err := svc.HeldSessionMessages(t.Context(), nil, "", binding); !errors.Is(err, platforms.ErrNotFound) {
		t.Fatalf("internal execution ID = %v", err)
	}
	if _, err := svc.HeldSessionMessages(t.Context(), nil, "r-remote:test", root); err == nil {
		t.Fatal("another owner's scope was accepted")
	}
	unlock, _ := srv.handoffModule().Lock(root)
	if _, err := svc.CancelHeldMessage(t.Context(), nil, "", root, got.MessageID); !errors.Is(err, internalmcp.ErrSessionChanging) {
		t.Fatalf("cancel during another change = %v", err)
	}
	unlock()
	if out, err := svc.CancelHeldMessage(t.Context(), nil, "", root, got.MessageID); err != nil || out.SessionID != root {
		t.Fatalf("cancel = %+v, %v", out, err)
	}
}
