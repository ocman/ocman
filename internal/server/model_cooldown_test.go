package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/state"
)

// cooldownRig is a server whose "opencode" session s1 lives in a project
// listing a/x then b/y. last is the session's newest message JSON; sent
// records the model each delivered prompt carried.
type cooldownRig struct {
	srv    *Server
	mu     sync.Mutex
	busy   bool
	last   string
	sent   []string
	msgs   []string
	aborts int
}

func newCooldownRig(t *testing.T) *cooldownRig {
	return newCooldownRigWith(t, state.ProjectSettings{Models: []string{"a/x", "b/y"}})
}

func newCooldownRigWith(t *testing.T, ps state.ProjectSettings) *cooldownRig {
	t.Helper()
	srv, reg := newSessionsTestServer(t)
	if err := srv.stateDB.SetProjectSettings(t.Context(), "/src/foo", ps); err != nil {
		t.Fatal(err)
	}
	r := &cooldownRig{srv: srv}
	reg.Register(&fakePlatform{
		PlatformID:  "opencode",
		SessionList: []db.Session{mkSession("opencode", "s1", "t", 1)},
		SendMessageFn: func(req platforms.SendMessageRequest) error {
			r.mu.Lock()
			defer r.mu.Unlock()
			r.sent = append(r.sent, req.Model)
			r.msgs = append(r.msgs, req.Message)
			return nil
		},
		AbortFn: func(platforms.AbortRequest) error {
			r.mu.Lock()
			defer r.mu.Unlock()
			r.aborts++
			return nil
		},
		SessionFn: func(id string) (*platforms.SessionDetail, error) {
			r.mu.Lock()
			defer r.mu.Unlock()
			status := db.StatusDone
			if r.busy {
				status = db.StatusBusy
			}
			d := &platforms.SessionDetail{Session: &db.Session{ID: id, Directory: "/src/foo", Status: status}}
			if r.last != "" {
				d.Messages = []db.Message{{ID: "m1", Data: []byte(r.last)}}
			}
			return d, nil
		},
	})
	return r
}

const runningAssistant = `{"role":"assistant","providerID":"a"}`

// A message held for the next turn must drain to the fallback provider:
// the cooldown is recorded on the idle edge before the flush runs.
func TestQueuedMessageSkipsProviderThatJustHitQuota(t *testing.T) {
	r := newCooldownRig(t)
	r.busy, r.last = true, runningAssistant
	rr := httptest.NewRecorder()
	serveSessionRoute(r.srv.handleSessionMessage, rr, httptest.NewRequest(http.MethodPost, "/api/session/s1/message?platform=opencode",
		strings.NewReader(`{"message":"held","queue":true}`)))
	if rr.Code != http.StatusNoContent {
		t.Fatalf("queue post = %d; body=%s", rr.Code, rr.Body)
	}
	r.mu.Lock()
	r.busy = false
	r.last = `{"role":"assistant","providerID":"a","error":{"name":"APIError","data":{"statusCode":429,"responseHeaders":{}}}}`
	r.mu.Unlock()
	r.srv.onSessionIdle("opencode", "s1")
	if err := r.srv.queueFlushWorker().Drain(t.Context()); err != nil {
		t.Fatal(err)
	}
	r.mu.Lock()
	if len(r.msgs) != 1 || r.msgs[0] != continuationPrompt || r.sent[0] != "b/y" {
		t.Fatalf("first edge sent %v %q, want only the continuation on b/y", r.sent, r.msgs)
	}
	// The continuation's turn ends cleanly; its idle edge drains the
	// held message, still past the cooled provider.
	r.last = `{"role":"assistant","providerID":"b","finish":"stop"}`
	r.mu.Unlock()
	r.srv.onSessionIdle("opencode", "s1")
	if err := r.srv.queueFlushWorker().Drain(t.Context()); err != nil {
		t.Fatal(err)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.msgs) != 2 || r.msgs[1] != "held" || r.sent[1] != "b/y" {
		t.Fatalf("second edge sent %v %q, want held on b/y", r.sent, r.msgs)
	}
}

func TestSessionModelsCarryCooldown(t *testing.T) {
	srv, reg := newSessionsTestServer(t)
	reg.Register(&fakePlatform{
		PlatformID:  "opencode",
		SessionList: []db.Session{mkSession("opencode", "s1", "t", 1)},
		SessionModelsFn: func() *platforms.SessionModelsResponse {
			return &platforms.SessionModelsResponse{Models: []platforms.SessionModel{
				{Provider: "a", Model: "x"}, {Provider: "b", Model: "y"},
			}}
		},
	})
	srv.sessions.RecordCooldown(t.Context(), "a", time.Hour)

	rr := httptest.NewRecorder()
	serveSessionRoute(srv.handleSessionModels, rr, httptest.NewRequest(http.MethodGet, "/api/session/s1/models", nil))
	var body platforms.SessionModelsResponse
	mustUnmarshal(t, rr.Body.Bytes(), &body)
	if len(body.Models) != 2 {
		t.Fatalf("models = %+v", body.Models)
	}
	if c := body.Models[0].CooldownUntil; c == nil || time.Until(*c) < 50*time.Minute {
		t.Errorf("a cooldown = %v, want ~1h", c)
	}
	if c := body.Models[1].CooldownUntil; c != nil {
		t.Errorf("b cooldown = %v, want none", c)
	}
}
