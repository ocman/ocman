package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
)

type ctxAwareTaskPlatform struct {
	*fakePlatform
	sessionCtxFn func(ctx context.Context, id string) (*platforms.SessionDetail, error)
}

func (p *ctxAwareTaskPlatform) Session(ctx context.Context, id string, limit, offset int) (*platforms.SessionDetail, error) {
	if p.sessionCtxFn != nil {
		return p.sessionCtxFn(ctx, id)
	}
	return p.fakePlatform.Session(ctx, id, limit, offset)
}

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

func TestHandleSessionTasks_StopsAtFatalIdentityErrorBeforeFetchingLaterTasks(t *testing.T) {
	s, local, _ := identityHTTPFixture(t)
	var fetched atomic.Int32
	local.SessionFn = func(id string) (*platforms.SessionDetail, error) {
		fetched.Add(1)
		return &platforms.SessionDetail{Session: &db.Session{ID: id}, Messages: []db.Message{}, Parts: []db.Part{}}, nil
	}

	req := httptest.NewRequest(
		http.MethodGet,
		"/api/session/root/tasks?platform="+string(local.ID())+"&ids=ocm_00000000-0000-0000-0000-000000000000,task-after",
		nil,
	)
	w := httptest.NewRecorder()
	s.handleSessionTasks(w, req)

	if w.Code != http.StatusNotImplemented {
		t.Fatalf("status = %d, want 501: %s", w.Code, w.Body.String())
	}
	if got := fetched.Load(); got != 0 {
		t.Fatalf("fetched %d later tasks after fatal identity error, want 0", got)
	}
}

func TestHandleSessionTasks_CancelsLaterTaskOnEarlierHistoryError(t *testing.T) {
	s, local, _ := identityHTTPFixture(t)

	laterStarted := make(chan struct{})
	laterCanceled := make(chan struct{})
	wrapped := &ctxAwareTaskPlatform{
		fakePlatform: local,
		sessionCtxFn: func(ctx context.Context, id string) (*platforms.SessionDetail, error) {
			if id == "task-1" {
				// Wait until task-2 is in flight before returning ErrHistoryUnavailable.
				select {
				case <-laterStarted:
				case <-time.After(2 * time.Second):
					t.Errorf("timed out waiting for task-2 to start")
				}
				return nil, platforms.ErrHistoryUnavailable
			}
			close(laterStarted)
			select {
			case <-ctx.Done():
				close(laterCanceled)
				return nil, ctx.Err()
			case <-time.After(2 * time.Second):
				t.Errorf("task-2 context was not canceled after earlier task returned ErrHistoryUnavailable")
				return &platforms.SessionDetail{Session: &db.Session{ID: id}}, nil
			}
		},
	}
	s.registry.Register(wrapped)

	req := httptest.NewRequest(
		http.MethodGet,
		"/api/session/root/tasks?platform="+string(local.ID())+"&ids=task-1,task-2",
		nil,
	)
	w := httptest.NewRecorder()
	s.handleSessionTasks(w, req)

	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503: %s", w.Code, w.Body.String())
	}
	select {
	case <-laterCanceled:
	case <-time.After(2 * time.Second):
		t.Fatal("expected later task context to be canceled")
	}
}

func TestHandleSessionTasks_ReturnsSettledHistoryErrorBeforeLaterWorkerExits(t *testing.T) {
	s, local, _ := identityHTTPFixture(t)

	laterStarted := make(chan struct{})
	releaseLater := make(chan struct{})
	laterExited := make(chan struct{})
	defer func() {
		close(releaseLater)
		<-laterExited
	}()

	wrapped := &ctxAwareTaskPlatform{
		fakePlatform: local,
		sessionCtxFn: func(_ context.Context, id string) (*platforms.SessionDetail, error) {
			if id == "task-1" {
				select {
				case <-laterStarted:
				case <-time.After(2 * time.Second):
					t.Errorf("timed out waiting for task-2 to start")
				}
				return nil, platforms.ErrHistoryUnavailable
			}
			close(laterStarted)
			// Simulate a synchronous lookup that ignores context cancellation.
			<-releaseLater
			close(laterExited)
			return &platforms.SessionDetail{Session: &db.Session{ID: id}}, nil
		},
	}
	s.registry.Register(wrapped)

	req := httptest.NewRequest(
		http.MethodGet,
		"/api/session/root/tasks?platform="+string(local.ID())+"&ids=task-1,task-2",
		nil,
	)
	w := httptest.NewRecorder()
	s.handleSessionTasks(w, req)

	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503: %s", w.Code, w.Body.String())
	}
	select {
	case <-laterExited:
		t.Fatal("handler waited for unrelated later worker to exit before returning 503")
	default:
	}
}
