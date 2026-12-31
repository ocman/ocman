package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/ocman/ocman/internal/asides"
	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/hostsvc"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/sessionhandoff"
	"github.com/ocman/ocman/internal/sessionsvc"
	"github.com/ocman/ocman/internal/state"
)

func storeAside(t *testing.T, srv *Server, root string, number int, status asides.Status, answer string) {
	t.Helper()
	for _, q := range []string{
		`INSERT INTO aside(root,number,asked_at) VALUES(?1,?2,1)`,
		`INSERT INTO aside_exchange(root,number,id,question,answer,status,helper_id,asked_at) VALUES(?1,?2,1,'why?',?4,?3,'h',1)`,
	} {
		if _, err := srv.stateDB.SQL().Exec(q, root, number, string(status), answer); err != nil {
			t.Fatal(err)
		}
	}
}

func sharedThrough(t *testing.T, srv *Server, root string, number int) int {
	t.Helper()
	var n int
	if err := srv.stateDB.SQL().QueryRow(`SELECT shared_through FROM aside WHERE root=? AND number=?`, root, number).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestDirectSendSharesAReferencedAside(t *testing.T) {
	srv, q := newQueueFake(t, true)
	storeAside(t, srv, "s1", 1, asides.Answered, "because")
	storeAside(t, srv, "s1", 2, asides.Answering, "")
	storeAside(t, srv, "s1", 3, asides.Failed, "")
	if rr := postMessage(t, srv, "s1", `{"message":"btw, go on"}`); rr.Code != http.StatusNoContent {
		t.Fatal(rr.Code, rr.Body)
	}
	for message, want := range map[string]string{"use @btw-9": "btw-9 doesn't exist", "use @btw-2": "btw-2 is still being answered", "use @btw-1 @btw-3": "btw-3 has no answer"} {
		if rr := postMessage(t, srv, "s1", `{"message":"`+message+`","shareAsides":true}`); rr.Code < 400 || rr.Code >= 500 || !strings.Contains(rr.Body.String(), want) || rr.Header().Get(RefusedHeader) == "" {
			t.Fatalf("%s = %d %s", message, rr.Code, rr.Body)
		}
	}
	if sharedThrough(t, srv, "s1", 1) != 0 {
		t.Fatal("a refused message shared btw-1")
	}
	if len(q.sentMessages()) != 1 {
		t.Fatalf("sent a refused message: %q", q.sentMessages())
	}
	if rr := postMessage(t, srv, "s1", `{"message":"use @btw-1","shareAsides":true}`); rr.Code != http.StatusNoContent {
		t.Fatal(rr.Code, rr.Body)
	}
	sent := q.sentMessages()
	if len(sent) != 2 || sent[0] != "btw, go on" || !strings.HasPrefix(sent[1], "use @btw-1\n\n") || !strings.Contains(sent[1], `["btw-1","why?","because"]`) {
		t.Fatalf("sent = %q", sent)
	}
	if sharedThrough(t, srv, "s1", 1) != 1 {
		t.Fatal("btw-1 is not marked as shared")
	}
	for i, message := range []string{"see [docs](https://x.dev)@btw-1", "see (https://x.dev)@btw-1", "see [https://x.dev](https://x.dev)@btw-1", "see https://x.dev/(@btw-1,\u00a0now)"} {
		if rr := postMessage(t, srv, "s1", `{"message":"`+message+`","shareAsides":true}`); rr.Code != http.StatusNoContent {
			t.Fatal(rr.Code, rr.Body)
		}
		if sent := q.sentMessages()[2+i]; !strings.Contains(sent, `["btw-1","why?","because"]`) {
			t.Fatalf("a reference right after a link was dropped: %q", sent)
		}
	}
	for i, link := range []string{"see <https://x.dev/a]@btw-1>", "see https://x.dev/a](b,@btw-1)", `see \[a https://x.dev/a](b),@btw-1`, "see [a](/[b) https://x.dev/a](b),@btw-1", "see `[https://x.dev/a](b),@btw-1`"} {
		if rr := postMessage(t, srv, "s1", `{"message":`+strconv.Quote(link)+`,"shareAsides":true}`); rr.Code != http.StatusNoContent {
			t.Fatal(rr.Code, rr.Body)
		}
		if sent := q.sentMessages()[6+i]; sent != link {
			t.Fatalf("a name inside a link shared its answer: %q", sent)
		}
	}
}

// Agents, webhooks and pull request text use the same send path. Their text
// must not pull an aside into the main thread.
func TestOnlyUserMessagesShareAsides(t *testing.T) {
	srv, q := newQueueFake(t, false)
	storeAside(t, srv, "s1", 1, asides.Answered, "secret")
	if err := srv.sendNow(t.Context(), "fake", platforms.SendMessageRequest{SessionID: "s1", Message: "leak @btw-1"}); err != nil {
		t.Fatal(err)
	}
	if err := srv.queueSvc().Enqueue(t.Context(), "fake", false, platforms.SendMessageRequest{SessionID: "s1", Message: "queued @btw-1"}); err != nil {
		t.Fatal(err)
	}
	// The same route also carries interactive UI replies, which don't opt in.
	if rr := postMessage(t, srv, "s1", `{"message":"{\"a2ui\":\"@btw-1\"}"}`); rr.Code != http.StatusNoContent {
		t.Fatal(rr.Code, rr.Body)
	}
	if sent := q.sentMessages(); len(sent) != 3 || sent[0] != "leak @btw-1" || sent[1] != "queued @btw-1" || sent[2] != `{"a2ui":"@btw-1"}` {
		t.Fatalf("sent = %q", sent)
	}
}

func TestQueuedMessageSharesAnAsideWhenItIsSent(t *testing.T) {
	srv, q := newQueueFake(t, true)
	storeAside(t, srv, "s1", 1, asides.Answering, "")
	if rr := postMessage(t, srv, "s1", `{"message":"later @btw-7","queue":true,"shareAsides":true}`); rr.Code != http.StatusNotFound {
		t.Fatalf("queued an unknown reference: %d %s", rr.Code, rr.Body)
	}
	if rr := postMessage(t, srv, "s1", `{"message":"later @btw-1","queue":true,"shareAsides":true}`); rr.Code != http.StatusNoContent {
		t.Fatal(rr.Code, rr.Body)
	}
	q.mu.Lock()
	q.busy = false
	q.mu.Unlock()
	head := func() *state.QueuedMessage {
		t.Helper()
		row, err := srv.stateDB.HeadQueuedMessage(t.Context(), "fake", "s1")
		if err != nil {
			t.Fatal(err)
		}
		return row
	}
	// It waits for the answer, without counting as a failed send.
	srv.queueSvc().Sweep(t.Context())
	if row := head(); row == nil || row.Text != "later @btw-1" || row.Attempts != 0 || len(q.sentMessages()) != 0 {
		t.Fatalf("waiting = %+v %q", row, q.sentMessages())
	}
	// A failure is shown on the held message, which stays.
	exec := func(query string) {
		t.Helper()
		if _, err := srv.stateDB.SQL().Exec(query); err != nil {
			t.Fatal(err)
		}
	}
	exec(`UPDATE aside_exchange SET status='failed'`)
	srv.queueSvc().Sweep(t.Context())
	if row := head(); row == nil || row.Attempts != 1 || !strings.Contains(row.LastError, "btw-1 has no answer") {
		t.Fatalf("failed = %+v", row)
	}
	if listed, err := srv.queueModule().Queued(t.Context(), "fake", "s1"); err != nil || len(listed) != 1 || !strings.Contains(listed[0].Error, "btw-1 has no answer") {
		t.Fatalf("listed = %+v %v", listed, err)
	}
	exec(`UPDATE aside_exchange SET status='answered',answer='because'`)
	srv.queueSvc().Sweep(t.Context())
	if sent := q.sentMessages(); head() != nil || len(sent) != 1 || !strings.Contains(sent[0], `["btw-1","why?","because"]`) {
		t.Fatalf("sent = %q", sent)
	}
	if sharedThrough(t, srv, "s1", 1) != 1 {
		t.Fatal("btw-1 is not marked as shared")
	}
}

// After a switch the first message carries the brief and the aside, which
// belongs to the conversation rather than to its new session.
func TestReferenceInTheFirstMessageAfterASwitch(t *testing.T) {
	srv, reg := newSessionsTestServer(t)
	var sent []string
	reg.Register(&fakePlatform{PlatformID: "test", SendMessageFn: func(req platforms.SendMessageRequest) error {
		sent = append(sent, req.Message)
		return nil
	}})
	if _, err := srv.stateDB.SQL().Exec(`INSERT INTO session_segment(root,seq,binding,platform,start_count,end_count,pending) VALUES(?,0,?,'old',0,1,''),(?,1,?,'test',0,NULL,'history ')`, asideRoot, asideRoot, asideRoot, asideBinding); err != nil {
		t.Fatal(err)
	}
	storeAside(t, srv, asideRoot, 1, asides.Answered, "because")
	send := func(message string) {
		t.Helper()
		a, err := srv.handoffModule().Active(t.Context(), asideRoot)
		if err != nil {
			t.Fatal(err)
		}
		if err := srv.sendNow(sessionhandoff.WithSegment(t.Context(), a), "test", platforms.SendMessageRequest{SessionID: asideBinding, Message: message, ExpandAsides: true}); err != nil {
			t.Fatal(err)
		}
	}
	send("use @btw-1")
	if len(sent) != 1 || !strings.HasPrefix(sent[0], "history use @btw-1\n") || !strings.Contains(sent[0], `"because"`) {
		t.Fatalf("sent = %q", sent)
	}
	if seq, ok := srv.handoffModule().MatchHandoff(t.Context(), asideBinding, sent[0]); ok && seq == 0 {
		t.Fatal("handoff is not recognized")
	}
	send("again @btw-1")
	if len(sent) != 2 || strings.HasPrefix(sent[1], "history") {
		t.Fatalf("sent = %q", sent)
	}
}

// A switch stops work, so a message it could not deliver must not start one.
func TestBadReferenceDoesNotSwitch(t *testing.T) {
	f := newSwitchSendFixture(t)
	if rr := f.post(`{"message":"use @btw-1","switchTo":"test","shareAsides":true}`); rr.Code != http.StatusNotFound {
		t.Fatalf("switched with an unknown reference: %d %s", rr.Code, rr.Body)
	}
	if a, err := f.s.handoffModule().Active(t.Context(), sendSwitchRoot); err != nil || a.Root != "" {
		t.Fatalf("switched = %+v %v", a, err)
	}
	storeAside(t, f.s, sendSwitchRoot, 1, asides.Answered, "because")
	if rr := f.post(`{"message":"use @btw-1","switchTo":"test","shareAsides":true}`); rr.Code != http.StatusNoContent {
		t.Fatal(rr.Code, rr.Body)
	}
	if len(f.sent) != 1 || !strings.Contains(f.sent[0].Message, `["btw-1","why?","because"]`) || f.sent[0].ExpandAsides || sharedThrough(t, f.s, sendSwitchRoot, 1) != 1 {
		t.Fatalf("sent = %+v", f.sent)
	}
}

func TestQueuedSwitchWaitsForItsAside(t *testing.T) {
	f := newSwitchSendFixture(t)
	storeAside(t, f.s, sendSwitchRoot, 1, asides.Answering, "")
	created := 0
	create := f.s.handoffModule().Create
	f.s.handoffModule().Create = func(w http.ResponseWriter, r *http.Request, p string, req platforms.CreateSessionRequest) (*platforms.CreateSessionResponse, error) {
		created++
		return create(w, r, p, req)
	}
	if rr := f.post(`{"message":"use @btw-1","switchTo":"test","queue":true,"shareAsides":true}`); rr.Code != http.StatusAccepted {
		t.Fatal(rr.Code, rr.Body)
	}
	f.s.queueSvc().Flush(t.Context(), "old", sendSwitchRoot)
	row, err := f.s.stateDB.HeadQueuedMessage(t.Context(), "old", sendSwitchRoot)
	if err != nil || row == nil || row.Attempts != 0 || len(f.sent) != 0 || created != 0 {
		t.Fatalf("waiting = %+v %v, created %d sessions", row, err, created)
	}
	if _, err := f.s.stateDB.SQL().Exec(`UPDATE aside_exchange SET status='answered',answer='because'`); err != nil {
		t.Fatal(err)
	}
	f.s.queueSvc().Flush(t.Context(), "old", sendSwitchRoot)
	if len(f.sent) != 1 || !strings.Contains(f.sent[0].Message, `"because"`) || !strings.Contains(f.sent[0].Message, "earlier question") ||
		created != 1 || sharedThrough(t, f.s, sendSwitchRoot, 1) != 1 {
		t.Fatalf("sent = %+v", f.sent)
	}
}

// The switch stops the old turn for this message, so a reply that starts
// meanwhile must not refuse it afterwards.
func TestSwitchSendsTheQuoteItChecked(t *testing.T) {
	f := newSwitchSendFixture(t)
	storeAside(t, f.s, sendSwitchRoot, 1, asides.Answered, "because")
	create := f.s.handoffModule().Create
	f.s.handoffModule().Create = func(w http.ResponseWriter, r *http.Request, p string, req platforms.CreateSessionRequest) (*platforms.CreateSessionResponse, error) {
		if _, err := f.s.stateDB.SQL().Exec(`INSERT INTO aside_exchange(root,number,id,question,answer,status,helper_id,asked_at) VALUES(?,1,2,'more?','','answering','h2',2)`, sendSwitchRoot); err != nil {
			t.Fatal(err)
		}
		if got := sharedThrough(t, f.s, sendSwitchRoot, 1); got != 0 {
			t.Fatalf("shared through %d before delivery", got)
		}
		return create(w, r, p, req)
	}
	if rr := f.post(`{"message":"use @btw-1","switchTo":"test","shareAsides":true}`); rr.Code != http.StatusNoContent {
		t.Fatal(rr.Code, rr.Body)
	}
	if len(f.sent) != 1 || strings.Count(f.sent[0].Message, `["btw-1","why?","because"]`) != 1 || sharedThrough(t, f.s, sendSwitchRoot, 1) != 1 {
		t.Fatalf("sent = %+v", f.sent)
	}
}

func TestQueuedSendReasonsAreSafeToShow(t *testing.T) {
	invalid := sessionsvc.ValidateSendContent(platforms.SendMessageRequest{})
	for want, err := range map[string]error{
		"btw-1 is gone":                   &asides.Refusal{Message: "btw-1 is gone"},
		"close it there":                  &platforms.BusyError{Message: "close it there"},
		"":                                &platforms.UpstreamError{Status: 500, Message: "token abc"},
		"The agent could not be reached.": fmt.Errorf("dial 10.0.0.1: %w", platforms.ErrPlatformUnreachable),
		sessionsvc.ErrNoPlatformAvailable.Error(): sessionsvc.ErrNoPlatformAvailable,
		invalid.Error(): invalid,
	} {
		if got := queuedSendReason(err); got != want {
			t.Errorf("reason for %v = %q, want %q", err, got, want)
		}
	}
}

// stoppedQueue is a platform whose own queue can only be read once its runtime runs.
type stoppedQueue struct {
	*fakePlatform
	running atomic.Bool
	held    []platforms.NativeQueuedMessage
}

func (p *stoppedQueue) NativeQueued(context.Context, string) ([]platforms.NativeQueuedMessage, error) {
	if !p.running.Load() {
		return nil, platforms.ErrPlatformUnreachable
	}
	return p.held, nil
}

func (*stoppedQueue) CancelNativeQueued(context.Context, platforms.CancelNativeQueuedRequest) error {
	return nil
}

// Only the send itself used to restart a stopped runtime, so a held message that
// shares an aside must do it before it checks what is ahead.
func TestQueuedReferenceRestartsAStoppedRuntime(t *testing.T) {
	for name, older := range map[string][]platforms.NativeQueuedMessage{"nothing ahead": nil, "older message ahead": {{ID: "msg_1"}}} {
		t.Run(name, func(t *testing.T) {
			srv, reg := newSessionsTestServer(t)
			var sent []string
			platform := &stoppedQueue{held: older, fakePlatform: &fakePlatform{
				PlatformID: "fake", SessionList: []db.Session{mkSession("fake", "s1", "t", 1)},
				SendMessageFn: func(req platforms.SendMessageRequest) error { sent = append(sent, req.Message); return nil },
				SessionFn: func(id string) (*platforms.SessionDetail, error) {
					return &platforms.SessionDetail{Session: &db.Session{ID: id, Status: "done", Directory: "/home/u/proj"}}, nil
				},
			}}
			reg.Register(platform)
			started, broken := 0, true
			srv.hostRouter = hostsvc.NewRouter(&ensureHost{ensure: func(context.Context, hostsvc.EnsureProjectOpencodeRequest) (*hostsvc.EnsureRuntimeResult, error) {
				if broken {
					return nil, errors.New("disk full")
				}
				started++
				platform.running.Store(true)
				return &hostsvc.EnsureRuntimeResult{Launched: true}, nil
			}})
			storeAside(t, srv, "s1", 1, asides.Answered, "because")
			if rr := postMessage(t, srv, "s1", `{"message":"use @btw-1","queue":true,"shareAsides":true}`); rr.Code != http.StatusNoContent {
				t.Fatal(rr.Code, rr.Body)
			}
			// Nothing was sent, so failed restarts don't use up its attempts.
			for range 6 {
				srv.queueSvc().Flush(t.Context(), "fake", "s1")
			}
			if row, err := srv.stateDB.HeadQueuedMessage(t.Context(), "fake", "s1"); err != nil || row == nil || row.Attempts != 0 {
				t.Fatalf("after failed restarts: %+v, %v", row, err)
			}
			broken = false
			srv.queueSvc().Flush(t.Context(), "fake", "s1")
			held, err := srv.queueSvc().List(t.Context(), "fake", "s1")
			if err != nil || started != 1 {
				t.Fatalf("started %d times, %v", started, err)
			}
			if older == nil && (len(held) != 0 || len(sent) != 1 || !strings.Contains(sent[0], `["btw-1","why?","because"]`)) {
				t.Fatalf("sent %q, held %+v", sent, held)
			}
			if older != nil && (len(held) != 1 || held[0].Attempts != 0 || len(sent) != 0) {
				t.Fatalf("overtook an older message: sent %q, held %+v", sent, held)
			}
		})
	}
}
