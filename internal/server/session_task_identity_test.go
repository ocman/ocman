package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
)

type taskIdentityPlatform struct {
	*fakePlatform
	info platforms.SessionIdentity
}

type slowIdentityPlatform struct {
	*taskIdentityPlatform
	started, stopped chan struct{}
}

func (p *slowIdentityPlatform) SessionIdentity(ctx context.Context, _ platforms.SessionIdentityRequest) (*platforms.SessionIdentity, error) {
	close(p.started)
	<-ctx.Done()
	close(p.stopped)
	return nil, ctx.Err()
}

type waitingIdentityPlatform struct {
	*taskIdentityPlatform
	started <-chan struct{}
}

func (p *waitingIdentityPlatform) SessionIdentity(ctx context.Context, req platforms.SessionIdentityRequest) (*platforms.SessionIdentity, error) {
	select {
	case <-p.started:
		return p.taskIdentityPlatform.SessionIdentity(ctx, req)
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (*taskIdentityPlatform) SessionOwnerID() string    { return "remote" }
func (*taskIdentityPlatform) CanonicalSessionIDs() bool { return true }
func (p *taskIdentityPlatform) SessionIdentity(context.Context, platforms.SessionIdentityRequest) (*platforms.SessionIdentity, error) {
	return &p.info, nil
}
func (p *taskIdentityPlatform) SessionIdentities(context.Context, []string) ([]platforms.SessionIdentity, error) {
	return []platforms.SessionIdentity{p.info}, nil
}

func TestCanonicalTaskReadIgnoresOppositeOwnerNativeCache(t *testing.T) {
	s, local, _ := identityHTTPFixture(t)
	local.SessionFn = func(string) (*platforms.SessionDetail, error) {
		t.Fatal("remote task was read from colliding local native ID")
		return nil, nil
	}
	remoteID := "ocm_" + uuid.NewString()
	remote := &taskIdentityPlatform{fakePlatform: &fakePlatform{PlatformID: "r-remote:test"}, info: platforms.SessionIdentity{ID: remoteID, OwnerID: "remote", Platform: "test", SourceKey: "remote-source", Origin: "external", CreationState: "ready"}}
	remote.SessionFn = func(id string) (*platforms.SessionDetail, error) {
		if id != remoteID {
			t.Fatalf("remote adapter received noncanonical ID %s", id)
		}
		return &platforms.SessionDetail{Messages: []db.Message{{ID: "remote-message", SessionID: id}}, Parts: []db.Part{}}, nil
	}
	s.registry.Register(remote)
	s.registry.RememberSessions("test", []db.Session{{ID: "native"}})
	for _, id := range []string{remoteID, "native"} {
		w := httptest.NewRecorder()
		s.requireAuth(s.handleSessionTasks)(w, httptest.NewRequest(http.MethodGet, "/api/session/root/tasks?platform=r-remote:test&ids="+id, nil))
		if w.Code != 200 || !strings.Contains(w.Body.String(), `"remote-message"`) || !strings.Contains(w.Body.String(), remoteID) {
			t.Fatalf("wrong task response: %d %s", w.Code, w.Body.String())
		}
	}
}

func TestCanonicalSessionLinkResolvesOnHubWithoutOwnerLocalPlatform(t *testing.T) {
	s, _, _ := identityHTTPFixture(t)
	id := "ocm_" + uuid.NewString()
	slow := &slowIdentityPlatform{taskIdentityPlatform: &taskIdentityPlatform{fakePlatform: &fakePlatform{PlatformID: "r-slow:test"}}, started: make(chan struct{}), stopped: make(chan struct{})}
	s.registry.Register(slow)
	remote := &waitingIdentityPlatform{started: slow.started, taskIdentityPlatform: &taskIdentityPlatform{fakePlatform: &fakePlatform{PlatformID: "r-remote:test"}, info: platforms.SessionIdentity{ID: id, OwnerID: "remote", Platform: "test", SourceKey: "remote-source", Origin: "external", CreationState: "ready"}}}
	s.registry.Register(remote)
	req := httptest.NewRequest(http.MethodGet, "/api/session/"+id+"/info", nil)
	req.SetPathValue("id", id)
	w := httptest.NewRecorder()
	s.withOwnedSessionPath(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("platform") != string(remote.ID()) || r.PathValue("id") != id {
			t.Fatalf("resolved to %s, %s", r.URL.Query().Get("platform"), r.PathValue("id"))
		}
		w.WriteHeader(http.StatusNoContent)
	})(w, req)
	if w.Code != http.StatusNoContent {
		t.Fatalf("session link did not resolve: %d %s", w.Code, w.Body.String())
	}
	select {
	case <-slow.stopped:
	case <-t.Context().Done():
		t.Fatal("losing probe was not canceled")
	}
}
