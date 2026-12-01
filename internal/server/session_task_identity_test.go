package server

import (
	"context"
	"encoding/json"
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

func TestCanonicalSessionLinkResolvesOnColdHub(t *testing.T) {
	s, _, _ := identityHTTPFixture(t)
	id := "ocm_" + uuid.NewString()
	remote := &taskIdentityPlatform{fakePlatform: &fakePlatform{PlatformID: "r-remote:test"}, info: platforms.SessionIdentity{ID: id, OwnerID: "remote", Platform: "test", SourceKey: "remote-source", Origin: "external", CreationState: "ready"}}
	s.registry.Register(remote)
	req := httptest.NewRequest(http.MethodGet, "/api/session-identity?id="+id+"&ownerPlatform=r-remote%3Atest", nil)
	w := httptest.NewRecorder()
	s.handleSessionIdentity(w, req)
	var info platforms.SessionIdentity
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &info) != nil || info.ID != id || info.Platform != string(remote.ID()) {
		t.Fatalf("session link did not resolve: %d %s", w.Code, w.Body.String())
	}
}

func TestCanonicalSessionLinkResolvesOnOwnerAndRejectsOtherOwner(t *testing.T) {
	s, id := canonicalHTTPFixture(t)
	s.historyOwner = "owner"
	for _, tc := range []struct {
		scope string
		code  int
	}{
		{"r-owner%3Atest", http.StatusOK},
		{"r-offline%3Atest", http.StatusServiceUnavailable},
		{"test", http.StatusBadRequest},
	} {
		w := httptest.NewRecorder()
		s.handleSessionIdentity(w, httptest.NewRequest(http.MethodGet, "/api/session-identity?id="+id+"&ownerPlatform="+tc.scope, nil))
		if w.Code != tc.code || (tc.code == http.StatusOK && !strings.Contains(w.Body.String(), `"platform":"test"`)) {
			t.Errorf("scope %s: %d %s", tc.scope, w.Code, w.Body.String())
		}
	}
}
