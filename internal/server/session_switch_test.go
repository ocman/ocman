package server

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/queuesvc"
	"github.com/ocman/ocman/internal/state"
)

type switchSendFixture struct {
	s    *Server
	sent []platforms.SendMessageRequest
	fail error
}

const (
	sendSwitchRoot = "ocm_00000000-0000-4000-8000-000000000001"
	sendSwitchDest = "ocm_00000000-0000-4000-8000-000000000002"
)

func newSwitchSendFixture(t *testing.T) *switchSendFixture {
	t.Helper()
	s, reg := newSessionsTestServer(t)
	f := &switchSendFixture{s: s}
	text, _ := json.Marshal(map[string]string{"type": "text", "text": "earlier question"})
	reg.Register(&fakePlatform{PlatformID: "old", Caps: platforms.Capabilities{Composer: true, Handoff: platforms.TextHandoff(true, 64000)}, SessionFn: func(id string) (*platforms.SessionDetail, error) {
		return &platforms.SessionDetail{Session: &db.Session{ID: id, Directory: "/repo"}, TotalMessages: 1,
			Messages: []db.Message{{ID: "m1", SessionID: id, Data: json.RawMessage(`{"role":"user"}`)}},
			Parts:    []db.Part{{ID: "p1", MessageID: "m1", SessionID: id, Data: text}}}, nil
	}, SendMessageFn: func(req platforms.SendMessageRequest) error {
		t.Errorf("message reached the previous platform: %+v", req)
		return nil
	}})
	reg.Register(&fakePlatform{PlatformID: "test", Caps: platforms.Capabilities{Composer: true, Handoff: platforms.TextHandoff(true, 64000)}, SessionFn: func(id string) (*platforms.SessionDetail, error) {
		return &platforms.SessionDetail{Session: &db.Session{ID: id, Directory: "/repo"}}, nil
	}, SendMessageFn: func(req platforms.SendMessageRequest) error {
		f.sent = append(f.sent, req)
		return f.fail
	}})
	s.handoffModule().Create = func(_ http.ResponseWriter, _ *http.Request, p string, req platforms.CreateSessionRequest) (*platforms.CreateSessionResponse, error) {
		if p != "test" || req.Directory != "/repo" {
			t.Errorf("created %s %+v", p, req)
		}
		return &platforms.CreateSessionResponse{ID: sendSwitchDest}, nil
	}
	return f
}

func (f *switchSendFixture) post(body string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/api/session/"+sendSwitchRoot+"/message?platform=old", strings.NewReader(body))
	r.RemoteAddr = "127.0.0.1:1234"
	serveSessionRoute(f.s.handleSessionMessage, w, r)
	return w
}

// Sending with switchTo moves the conversation and delivers the message to the
// new execution with the transfer brief, in one request.
func TestMessageSwitchesPlatformOnSend(t *testing.T) {
	f := newSwitchSendFixture(t)
	w := f.post(`{"message":"continue here","switchTo":"test"}`)
	if w.Code != http.StatusNoContent || w.Header().Get(SwitchedHeader) != "test" {
		t.Fatalf("switching send: %d %v %s", w.Code, w.Header(), w.Body.String())
	}
	if len(f.sent) != 1 || f.sent[0].SessionID != sendSwitchDest {
		t.Fatalf("sent = %+v", f.sent)
	}
	msg := f.sent[0].Message
	if !strings.HasPrefix(msg, "Ocman conversation history") || !strings.Contains(msg, "earlier question") || !strings.HasSuffix(msg, "Current user request:\ncontinue here") {
		t.Fatalf("brief not attached: %q", msg)
	}
	a, err := f.s.handoffModule().Active(t.Context(), sendSwitchRoot)
	if err != nil || a.Binding != sendSwitchDest || a.Platform != "test" || a.Pending != "" {
		t.Fatalf("active %+v %v", a, err)
	}
}

// A delivery failure after the switch committed still tells the client the
// conversation moved, and keeps the brief for the retry.
func TestMessageSwitchReportsCommittedSwitchOnSendFailure(t *testing.T) {
	f := newSwitchSendFixture(t)
	f.fail = errors.New("destination rejected the prompt")
	w := f.post(`{"message":"continue here","switchTo":"test"}`)
	if w.Code < 400 || w.Header().Get(SwitchedHeader) != "test" {
		t.Fatalf("failed send: %d %v %s", w.Code, w.Header(), w.Body.String())
	}
	a, err := f.s.handoffModule().Active(t.Context(), sendSwitchRoot)
	if err != nil || a.Binding != sendSwitchDest || !strings.Contains(a.Pending, "earlier question") {
		t.Fatalf("brief lost after a failed send: %+v %v", a, err)
	}
}

func TestMessageSwitchQueued(t *testing.T) {
	f := newSwitchSendFixture(t)
	w := f.post(`{"message":"later","switchTo":"test","queue":true}`)
	if w.Code != http.StatusAccepted {
		t.Fatalf("queued switch: %d %s", w.Code, w.Body.String())
	}
	if a, _ := f.s.handoffModule().Active(t.Context(), sendSwitchRoot); a.Root != "" || len(f.sent) != 0 {
		t.Fatalf("queued switch changed state: %+v %v", a, f.sent)
	}
	if n, _ := f.s.stateDB.CountQueuedMessages(t.Context(), "old", sendSwitchRoot); n != 1 {
		t.Fatalf("queued switch held %d messages", n)
	}
	f.s.queueSvc().Flush(t.Context(), "old", sendSwitchRoot)
	if len(f.sent) != 1 || f.sent[0].SessionID != sendSwitchDest || !strings.HasSuffix(f.sent[0].Message, "later") {
		t.Fatalf("delivery: %+v", f.sent)
	}
	if n, _ := f.s.stateDB.CountQueuedMessages(t.Context(), "test", sendSwitchDest); n != 0 {
		t.Fatal("sent switch retained")
	}
}

func TestNonRestartableTurnDefersSwitch(t *testing.T) {
	f := newSwitchSendFixture(t)
	old, _ := f.s.registry.Get("old")
	p := old.(*fakePlatform)
	p.Caps.Handoff.InterruptRestart = false
	read := p.SessionFn
	p.SessionFn = func(id string) (*platforms.SessionDetail, error) {
		d, err := read(id)
		d.Session.Status = db.StatusBusy
		return d, err
	}
	w := f.post(`{"message":"later","switchTo":"test","reasoning":"high"}`)
	if w.Code != http.StatusAccepted {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
	f.s.queueSvc().Flush(t.Context(), "old", sendSwitchRoot)
	if len(f.sent) != 0 {
		t.Fatal("interrupted running turn")
	}
	p.SessionFn = read
	f.fail = errors.New("lost delivery reply")
	f.s.queueSvc().Flush(t.Context(), "old", sendSwitchRoot)
	rows, err := f.s.stateDB.ListQueuedMessages(t.Context(), "test", sendSwitchDest)
	if err != nil || len(rows) != 1 || !rows[0].Blocked || len(f.sent) != 1 || f.sent[0].Reasoning != "high" {
		t.Fatalf("delivery: %+v queue: %+v %v", f.sent, rows, err)
	}
}

// A confirmed switch stops the running turn. A queue drain prompted by that
// stop is deferred, so it cannot reach the previous execution.
func TestMessageSwitchStopsTurnAndDefersDrains(t *testing.T) {
	f := newSwitchSendFixture(t)
	old, _ := f.s.registry.Get("old")
	fake := old.(*fakePlatform)
	busy := true
	var drained []error
	fake.Caps.Abort = true
	read := fake.SessionFn
	fake.SessionFn = func(id string) (*platforms.SessionDetail, error) {
		d, err := read(id)
		if busy {
			d.Session.Status = db.StatusBusy
		}
		return d, err
	}
	fake.AbortFn = func(req platforms.AbortRequest) error {
		_, err := f.s.prepareQueuedSend(t.Context(), "old", platforms.SendMessageRequest{SessionID: sendSwitchRoot, Message: "held"})
		drained = append(drained, err)
		busy = false
		return nil
	}
	w := f.post(`{"message":"continue here","switchTo":"test"}`)
	var confirm platforms.SwitchConfirmation
	if err := json.Unmarshal(w.Body.Bytes(), &confirm); w.Code != http.StatusConflict || err != nil || confirm.Code != platforms.SwitchConfirmCode || len(confirm.Items) != 1 || confirm.Items[0].Kind != "turn" {
		t.Fatalf("confirmation: %d %s", w.Code, w.Body.String())
	}
	if len(f.sent) != 0 || w.Header().Get(SwitchedHeader) != "" {
		t.Fatalf("unconfirmed switch sent: %v", f.sent)
	}
	w = f.post(`{"message":"continue here","switchTo":"test","confirm":"` + confirm.Token + `"}`)
	if w.Code != http.StatusNoContent || w.Header().Get(SwitchedHeader) != "test" {
		t.Fatalf("confirmed switch: %d %s", w.Code, w.Body.String())
	}
	if len(drained) != 1 || !errors.Is(drained[0], queuesvc.ErrDeferred) {
		t.Fatalf("drain during switch: %v", drained)
	}
	if len(f.sent) != 1 || !strings.Contains(f.sent[0].Message, "- turn: The response in progress") {
		t.Fatalf("stopped turn not described: %+v", f.sent)
	}
}

// Content the send would reject is refused before the switch stops any work
// or commits a binding, even with a valid confirmation.
func TestMessageSwitchValidatesContentBeforeStopping(t *testing.T) {
	f := newSwitchSendFixture(t)
	old, _ := f.s.registry.Get("old")
	fake := old.(*fakePlatform)
	fake.Caps.Abort = true
	read := fake.SessionFn
	aborted := 0
	fake.SessionFn = func(id string) (*platforms.SessionDetail, error) {
		d, err := read(id)
		if aborted == 0 {
			d.Session.Status = db.StatusBusy
		}
		return d, err
	}
	fake.AbortFn = func(platforms.AbortRequest) error { aborted++; return nil }
	var confirm platforms.SwitchConfirmation
	if w := f.post(`{"message":"continue here","switchTo":"test"}`); w.Code != http.StatusConflict || json.Unmarshal(w.Body.Bytes(), &confirm) != nil || confirm.Token == "" {
		t.Fatalf("confirmation: %d %s", w.Code, w.Body.String())
	}
	w := f.post(`{"message":"","switchTo":"test","confirm":"` + confirm.Token + `"}`)
	if w.Code != http.StatusBadRequest || w.Header().Get(SwitchedHeader) != "" {
		t.Fatalf("empty switching send: %d %v %s", w.Code, w.Header(), w.Body.String())
	}
	if a, _ := f.s.handoffModule().Active(t.Context(), sendSwitchRoot); aborted != 0 || a.Root != "" || len(f.sent) != 0 {
		t.Fatalf("invalid send stopped work or switched: aborted %d, active %+v, sent %v", aborted, a, f.sent)
	}
}

// A held follow-up whose model belongs to the previous platform loses that
// override when it moves, so the destination replays it on its own default.
func TestMessageSwitchReplaysMovedFollowUpOnDestinationModel(t *testing.T) {
	f := newSwitchSendFixture(t)
	if err := f.s.stateDB.EnqueueMessage(t.Context(), state.QueuedMessage{ID: "q1", Platform: "old", SessionID: sendSwitchRoot, Text: "then deploy", Model: "old:prov/model-x", Reasoning: "high", Agent: "reviewer"}); err != nil {
		t.Fatal(err)
	}
	var confirm platforms.SwitchConfirmation
	if w := f.post(`{"message":"continue here","switchTo":"test"}`); w.Code != http.StatusConflict || json.Unmarshal(w.Body.Bytes(), &confirm) != nil || len(confirm.Items) != 1 {
		t.Fatalf("confirmation: %d %s", w.Code, w.Body.String())
	}
	if desc := confirm.Items[0].Description; desc != "then deploy; model, agent and reasoning overrides cleared" {
		t.Fatalf("confirmation does not say the override is cleared: %q", desc)
	}
	if w := f.post(`{"message":"continue here","switchTo":"test","confirm":"` + confirm.Token + `"}`); w.Code != http.StatusNoContent {
		t.Fatalf("confirmed switch: %d %s", w.Code, w.Body.String())
	}
	f.s.queueSvc().Flush(t.Context(), "test", sendSwitchDest)
	if len(f.sent) != 2 || f.sent[1].Message != "then deploy" || f.sent[1].Model != "" || f.sent[1].Agent != "" || f.sent[1].Reasoning != "" {
		t.Fatalf("moved follow-up not replayed on the destination default: %+v", f.sent)
	}
	if held, _ := f.s.queueSvc().List(t.Context(), "test", sendSwitchDest); len(held) != 0 {
		t.Fatalf("moved follow-up still held: %+v", held)
	}
}
