package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
)

func TestHandleSessionTasks_FetchesTasksInParallel(t *testing.T) {
	s, local, _ := identityHTTPFixture(t)

	var inFlight atomic.Int32
	bothRunning := make(chan struct{})
	var closed atomic.Bool

	local.SessionFn = func(id string) (*platforms.SessionDetail, error) {
		if inFlight.Add(1) >= 2 && closed.CompareAndSwap(false, true) {
			close(bothRunning)
		}
		defer inFlight.Add(-1)
		select {
		case <-bothRunning:
		case <-time.After(2 * time.Second):
			t.Errorf("task %s timed out waiting for sibling fetch (not parallel)", id)
		}
		return &platforms.SessionDetail{
			Session:  &db.Session{ID: id},
			Messages: []db.Message{},
			Parts:    []db.Part{},
		}, nil
	}

	req := httptest.NewRequest(http.MethodGet, "/api/session/root/tasks?platform="+string(local.ID())+"&ids=task-1,task-2", nil)
	w := httptest.NewRecorder()
	s.handleSessionTasks(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", w.Code, w.Body.String())
	}
	var body struct {
		Tasks map[string]struct {
			Platform string `json:"platform"`
		} `json:"tasks"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if len(body.Tasks) != 2 {
		t.Fatalf("got %d tasks, want 2: %+v", len(body.Tasks), body.Tasks)
	}
}

func TestHandleSessionTasks_PreservesEarlierHistoryErrorBeforeLaterIdentityError(t *testing.T) {
	s, local, _ := identityHTTPFixture(t)
	local.SessionFn = func(id string) (*platforms.SessionDetail, error) {
		if id == "task-syncing" {
			return nil, platforms.ErrHistoryUnavailable
		}
		return &platforms.SessionDetail{Session: &db.Session{ID: id}, Messages: []db.Message{}, Parts: []db.Part{}}, nil
	}

	// First task returns ErrHistoryUnavailable; second is an unknown canonical ID.
	// Request-order precedence must surface the earlier history-unavailable error.
	req := httptest.NewRequest(
		http.MethodGet,
		"/api/session/root/tasks?platform="+string(local.ID())+"&ids=task-syncing,ocm_00000000-0000-0000-0000-000000000000",
		nil,
	)
	w := httptest.NewRecorder()
	s.handleSessionTasks(w, req)

	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503 (history unavailable): %s", w.Code, w.Body.String())
	}
}
