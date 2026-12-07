package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/hostsvc"
	"github.com/ocman/ocman/internal/platforms"
)

func postMessage(t *testing.T, srv *Server, sessionID, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost,
		"/api/session/"+sessionID+"/message?platform=fake",
		strings.NewReader(body))
	rr := httptest.NewRecorder()
	serveSessionRoute(srv.handleSessionMessage, rr, req)
	return rr
}

// queueFake is the "fake" platform's view of session s1: it records sent
// messages and reports busy or done as toggled by setBusy.
type queueFake struct {
	mu   sync.Mutex
	busy bool
	sent []string
}

func newQueueFake(t *testing.T, busy bool) (*Server, *queueFake) {
	t.Helper()
	srv, reg := newSessionsTestServer(t)
	q := &queueFake{busy: busy}
	reg.Register(&fakePlatform{
		PlatformID:  "fake",
		SessionList: []db.Session{mkSession("fake", "s1", "t", 1)},
		SendMessageFn: func(req platforms.SendMessageRequest) error {
			q.mu.Lock()
			defer q.mu.Unlock()
			q.sent = append(q.sent, req.Message)
			return nil
		},
		SessionFn: func(id string) (*platforms.SessionDetail, error) {
			q.mu.Lock()
			defer q.mu.Unlock()
			status := db.StatusDone
			if q.busy {
				status = db.StatusBusy
			}
			return &platforms.SessionDetail{Session: &db.Session{ID: id, Status: status}}, nil
		},
	})
	return srv, q
}

func (q *queueFake) sentMessages() []string {
	q.mu.Lock()
	defer q.mu.Unlock()
	return slices.Clone(q.sent)
}

// A mid-turn send WITHOUT the queue flag (a plain Enter in the composer)
// goes straight to the platform so the running turn picks it up. It used
// to be force-queued, which delayed it until the whole turn ended.
func TestSessionMessage_BusySendsNowWithoutQueueFlag(t *testing.T) {
	srv, q := newQueueFake(t, true)

	if rr := postMessage(t, srv, "s1", `{"message":"interleave me"}`); rr.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want 204; body=%s", rr.Code, rr.Body)
	}

	if sent := q.sentMessages(); len(sent) != 1 || sent[0] != "interleave me" {
		t.Fatalf("sent = %v, want [interleave me] (mid-turn send is not held)", sent)
	}
	if n, err := srv.stateDB.CountQueuedMessages(t.Context(), "fake", "s1"); err != nil || n != 0 {
		t.Fatalf("queued = %d (err %v), want 0", n, err)
	}
}

func TestQueueFlush_BlockedSessionDoesNotBlockIndependentSession(t *testing.T) {
	srv, reg := newSessionsTestServer(t)
	blocked := make(chan struct{})
	started := make(chan struct{})
	independent := make(chan struct{})
	reg.Register(&fakePlatform{
		PlatformID: "fake",
		SessionList: []db.Session{
			mkSession("fake", "blocked", "blocked", 1),
			mkSession("fake", "independent", "independent", 1),
		},
		SendMessageFn: func(req platforms.SendMessageRequest) error {
			if req.SessionID == "blocked" {
				close(started)
				<-blocked
			} else {
				close(independent)
			}
			return nil
		},
		SessionFn: func(id string) (*platforms.SessionDetail, error) {
			return &platforms.SessionDetail{Session: &db.Session{ID: id, Status: db.StatusDone}}, nil
		},
	})
	for _, id := range []string{"blocked", "independent"} {
		if err := srv.queueSvc().Enqueue(t.Context(), "fake", true, platforms.SendMessageRequest{SessionID: id, Message: id}); err != nil {
			t.Fatal(err)
		}
	}

	srv.onSessionIdle("fake", "blocked")
	<-started
	srv.onSessionIdle("fake", "independent")
	select {
	case <-independent:
	case <-t.Context().Done():
		t.Fatal("independent queue flush was blocked by another session")
	}
	close(blocked)
	if err := srv.queueFlushWorker().Drain(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func TestSessionStatusReaderLatestMessageState(t *testing.T) {
	srv, reg := newSessionsTestServer(t)
	status := db.StatusWaiting
	messages := []db.Message{{ID: "assistant-1", TimeCreated: 200, Data: json.RawMessage(`{"role":"assistant","finish":"stop"}`)}}
	reg.Register(&fakePlatform{
		PlatformID:  "fake",
		SessionList: []db.Session{mkSession("fake", "s1", "t", 1)},
		SessionFn: func(string) (*platforms.SessionDetail, error) {
			return &platforms.SessionDetail{
				Session:  &db.Session{ID: "s1", Status: status},
				Messages: messages,
			}, nil
		},
	})
	inferer := srv.queueModule()
	if running, ok := inferer.TurnRunning(t.Context(), "fake", "s1"); running || !ok {
		t.Fatalf("waiting turn = (%v, %v), want (false, true)", running, ok)
	}

	if id, createdAt, running, completed, ok := inferer.LatestMessageState(t.Context(), "fake", "s1"); id != "assistant-1" || createdAt != 200 || running || !ok || !completed {
		t.Fatalf("latest state = (%q, %d, %v, %v, %v), want (assistant-1, 200, false, true, true)", id, createdAt, running, completed, ok)
	}
	status = db.StatusBusy
	if running, ok := inferer.TurnRunning(t.Context(), "fake", "s1"); !running || !ok {
		t.Fatalf("busy turn = (%v, %v), want (true, true)", running, ok)
	}
	if _, _, running, completed, ok := inferer.LatestMessageState(t.Context(), "fake", "s1"); !ok || !running || completed {
		t.Fatalf("busy completion = (%v, %v), want (false, true)", completed, ok)
	}
	status = db.StatusWaiting
	messages[0].Data = json.RawMessage(`{"role":"user"}`)
	if _, _, _, completed, ok := inferer.LatestMessageState(t.Context(), "fake", "s1"); !ok || completed {
		t.Fatalf("user completion = (%v, %v), want (false, true)", completed, ok)
	}
	messages[0].Data = json.RawMessage(`{`)
	if _, _, _, _, ok := inferer.LatestMessageState(t.Context(), "fake", "s1"); ok {
		t.Fatal("malformed message unexpectedly resolved")
	}
	messages = nil
	if id, createdAt, running, completed, ok := inferer.LatestMessageState(t.Context(), "fake", "s1"); id != "" || createdAt != 0 || running || !completed || !ok {
		t.Fatalf("empty session = (%q, %d, %v, %v, %v), want resolved idle baseline", id, createdAt, running, completed, ok)
	}
	// No platform named falls back to reverse lookup, which cannot resolve
	// an unknown session.
	if _, _, _, _, ok := inferer.LatestMessageState(t.Context(), "", "missing"); ok {
		t.Fatal("missing session unexpectedly resolved")
	}
	// A named platform that isn't registered fails closed rather than
	// resolving the id on some other machine.
	if _, _, _, _, ok := inferer.LatestMessageState(t.Context(), "r-GONE:fake", "s1"); ok {
		t.Fatal("unregistered platform unexpectedly resolved")
	}
	if running, ok := inferer.TurnRunning(t.Context(), "r-GONE:fake", "s1"); running || ok {
		t.Fatalf("missing turn = (%v, %v), want (false, false)", running, ok)
	}
}

// A store failure (e.g. a schema drift where queued_message is missing a
// column) must surface as a 500 rather than an empty queue, and must be
// logged so it is diagnosable from the server side.
func TestSessionQueue_StoreFailureIs500(t *testing.T) {
	srv, _ := newSessionsTestServer(t)
	// Closing the state DB makes every queue store call fail.
	srv.stateDB.Close()

	for _, tc := range []struct {
		name string
		req  *http.Request
		fn   func(http.ResponseWriter, *http.Request)
	}{
		{
			"list",
			httptest.NewRequest(http.MethodGet, "/api/session/s1/queue?platform=fake", nil),
			srv.handleSessionQueueList,
		},
		{
			"delete",
			httptest.NewRequest(http.MethodDelete, "/api/session/s1/queue/q_1?platform=fake", nil),
			srv.handleSessionQueueDelete,
		},
		{
			"move",
			httptest.NewRequest(http.MethodPost, "/api/session/s1/queue/q_1/move?platform=fake",
				strings.NewReader(`{"direction":-1}`)),
			srv.handleSessionQueueMove,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rr := httptest.NewRecorder()
			tc.fn(rr, tc.req)
			if rr.Code != http.StatusInternalServerError {
				t.Fatalf("status = %d, want 500; body=%s", rr.Code, rr.Body)
			}
		})
	}
}

// drainQueueUpdated reads the subscriber channel until it sees a
// queue.updated, returning its decoded messages. Fails if none arrives or
// if it is not for session s1, which every caller uses.
func drainQueueUpdated(t *testing.T, ch <-chan broadcastEvent) []queuedMessageView {
	t.Helper()
	deadline := time.After(2 * time.Second)
	for {
		select {
		case ev := <-ch:
			if ev.event != "ocman.queue.updated" {
				continue
			}
			var payload struct {
				SessionID string              `json:"sessionID"`
				Messages  []queuedMessageView `json:"messages"`
			}
			if err := json.Unmarshal(ev.data, &payload); err != nil {
				t.Fatalf("decode queue.updated: %v", err)
			}
			if payload.SessionID != "s1" {
				t.Fatalf("queue.updated sessionID = %q, want s1", payload.SessionID)
			}
			return payload.Messages
		case <-deadline:
			t.Fatal("no queue.updated broadcast within timeout")
			return nil
		}
	}
}

func TestSessionQueueMove_RejectsBadDirection(t *testing.T) {
	srv, reg := newSessionsTestServer(t)
	reg.Register(&fakePlatform{PlatformID: "fake", SessionList: []db.Session{mkSession("fake", "s1", "t", 1)}})
	req := httptest.NewRequest(http.MethodPost,
		"/api/session/s1/queue/q_x/move?platform=fake",
		strings.NewReader(`{"direction":5}`))
	rr := httptest.NewRecorder()
	srv.handleSessionQueueMove(rr, req)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 for bad direction", rr.Code)
	}
}

// A send into a session whose opencode instance is stale or gone must
// relaunch the project's instance via EnsureProjectOpencode and retry the
// send once. Worktree sessions run on the project's shared instance, so the
// relaunch folds the worktree back to the main checkout. When the relaunch
// fails, a direct send surfaces the error to the client (which owns the
// retry via the failed-send banner) instead of parking it in a queue the
// user never asked for, while a queued message stays queued so the next
// idle edge or sweep retries the relaunch too.
func TestSessionMessage_UnreachableRelaunchesOpencode(t *testing.T) {
	for _, tc := range []struct {
		name, dir, body string
		ensureErr       error
		flush           bool
		wantStatus      int
		wantAttempts    int
		wantQueued      []string
	}{
		{name: "relaunches and retries", dir: "/home/u/proj", body: `{"message":"hello"}`, wantStatus: http.StatusNoContent, wantAttempts: 2},
		{name: "folds worktree to project root", dir: "/home/u/.worktrees/proj/feat", body: `{"message":"hello"}`, wantStatus: http.StatusNoContent, wantAttempts: 2},
		{name: "failed relaunch surfaces direct send error", dir: "/home/u/proj", body: `{"message":"hello"}`, ensureErr: errors.New("tmux not available"), wantStatus: http.StatusServiceUnavailable, wantAttempts: 1},
		{name: "failed relaunch keeps queued message", dir: "/home/u/proj", body: `{"message":"hello","queue":true}`, ensureErr: errors.New("tmux not available"), flush: true, wantStatus: http.StatusNoContent, wantAttempts: 1, wantQueued: []string{"hello"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv, reg := newSessionsTestServer(t)
			var mu sync.Mutex
			var sent, ensuredDirs []string
			attempts := 0
			reg.Register(&fakePlatform{
				PlatformID:  "fake",
				SessionList: []db.Session{mkSession("fake", "s1", "t", 1)},
				SendMessageFn: func(req platforms.SendMessageRequest) error {
					mu.Lock()
					defer mu.Unlock()
					attempts++
					if attempts == 1 || tc.ensureErr != nil {
						return platforms.ErrPlatformUnreachable
					}
					sent = append(sent, req.Message)
					return nil
				},
				SessionFn: func(id string) (*platforms.SessionDetail, error) {
					return &platforms.SessionDetail{Session: &db.Session{ID: id, Status: "done", Directory: tc.dir}}, nil
				},
			})
			srv.hostRouter = hostsvc.NewRouter(&ensureHost{
				ensure: func(_ context.Context, req hostsvc.EnsureProjectOpencodeRequest) (*hostsvc.EnsureRuntimeResult, error) {
					mu.Lock()
					ensuredDirs = append(ensuredDirs, req.ProjectDir)
					mu.Unlock()
					if tc.ensureErr != nil {
						return nil, tc.ensureErr
					}
					return &hostsvc.EnsureRuntimeResult{Endpoint: "http://127.0.0.1:5599", RepoRoot: req.ProjectDir, Launched: true}, nil
				},
			})

			if rr := postMessage(t, srv, "s1", tc.body); rr.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d; body=%s", rr.Code, tc.wantStatus, rr.Body)
			}
			if tc.flush {
				srv.queueSvc().Flush(t.Context(), "fake", "s1")
			}
			mu.Lock()
			defer mu.Unlock()
			if len(ensuredDirs) != 1 || ensuredDirs[0] != "/home/u/proj" {
				t.Fatalf("ensured dirs = %v, want [/home/u/proj]", ensuredDirs)
			}
			if attempts != tc.wantAttempts {
				t.Fatalf("attempts = %d, want %d", attempts, tc.wantAttempts)
			}
			if tc.wantAttempts == 2 && (len(sent) != 1 || sent[0] != "hello") {
				t.Fatalf("sent = %v; want retry to deliver [hello]", sent)
			}
			list, _ := srv.queueSvc().List(t.Context(), "fake", "s1")
			var queued []string
			for _, m := range list {
				queued = append(queued, m.Text)
			}
			if !slices.Equal(queued, tc.wantQueued) {
				t.Fatalf("queue = %v, want %v", queued, tc.wantQueued)
			}
		})
	}
}

// lifecycleFake is a fakePlatform that serves the bounded lifecycle read.
type lifecycleFake struct {
	*fakePlatform
	lifecycle *platforms.SessionLifecycle
	err       error
	calls     int
}

func (f *lifecycleFake) SessionLifecycle(context.Context, string) (*platforms.SessionLifecycle, error) {
	f.calls++
	return f.lifecycle, f.err
}
