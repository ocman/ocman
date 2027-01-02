package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/ocman/ocman/internal/forge"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/projectforge"
)

type prSidebarSnapshotPlatform struct {
	*fakePlatform
	status platforms.PullRequestSidebarStatus
	links  []platforms.PullRequestSidebarLink
}

func (p *prSidebarSnapshotPlatform) PullRequestSidebar() ([]platforms.PullRequestSidebarLink, platforms.PullRequestSidebarStatus) {
	return p.links, p.status
}

type unavailablePRSidebarOwner struct {
	*prSidebarSnapshotPlatform
	identityCalls int
}

func (*unavailablePRSidebarOwner) CanonicalSessionIDs() bool { return true }
func (*unavailablePRSidebarOwner) SessionOwnerID() string    { return "box" }
func (p *unavailablePRSidebarOwner) SessionIdentity(context.Context, platforms.SessionIdentityRequest) (*platforms.SessionIdentity, error) {
	p.identityCalls++
	return nil, platforms.ErrRemoteOffline
}
func (*unavailablePRSidebarOwner) SessionIdentities(context.Context, []string) ([]platforms.SessionIdentity, error) {
	return nil, platforms.ErrRemoteOffline
}

func TestRemotePRSidebarReadsUseSnapshotThroughModuleRouter(t *testing.T) {
	s, _, _ := identityHTTPFixture(t)
	id := eventCatalogueRow(t, s, "box", "source")
	p := &unavailablePRSidebarOwner{prSidebarSnapshotPlatform: &prSidebarSnapshotPlatform{
		fakePlatform: &fakePlatform{PlatformID: "r-box:claudecode"}, status: platforms.PRSidebarReady,
		links: []platforms.PullRequestSidebarLink{{SessionID: id, Remote: forge.Remote{Host: "github.com", Repo: "team/repo"}, Number: 42, PR: forge.PR{Title: "Saved PR"}}},
	}}
	s.registry.Register(p)
	mux := http.NewServeMux()
	s.prWorkflowModule().Routes(moduleRouter{s: s, mux: mux})
	for _, tc := range []struct {
		method, id, query, peer string
		code                    int
		visible                 bool
	}{
		{http.MethodGet, id, "&sidebar=1&snapshot=true", "127.0.0.1:12345", 200, true},
		{http.MethodGet, id, "&sidebar=1", "127.0.0.1:12345", 200, true},
		{http.MethodGet, id, "&sidebar=1&snapshot=true", "192.0.2.1:12345", 403, false},
		{http.MethodGet, "native-id", "&sidebar=1", "127.0.0.1:12345", 400, false},
		{http.MethodPost, id, "&sidebar=1", "127.0.0.1:12345", 502, false},
	} {
		req := httptest.NewRequest(tc.method, "/api/session/"+tc.id+"/pull-requests?platform=r-box:claudecode"+tc.query, nil)
		req.RemoteAddr = tc.peer
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		if w.Code != tc.code || strings.Contains(w.Body.String(), "Saved PR") != tc.visible {
			t.Errorf("%s %s from %s: got %d %s; want %d, visible=%v", tc.method, tc.query, tc.peer, w.Code, w.Body, tc.code, tc.visible)
		}
	}
	if p.identityCalls != 1 {
		t.Fatalf("expected the mutation alone to call the owner, got %d calls", p.identityCalls)
	}
}

func TestSidebarPRLinkedSessionsDistinguishesUnavailableFromEmpty(t *testing.T) {
	s, reg := newSessionsTestServer(t)
	p := &prSidebarSnapshotPlatform{fakePlatform: &fakePlatform{PlatformID: "r-box:fake"}, status: platforms.PRSidebarPending}
	reg.Register(p)
	if got, err := s.sidebarPRLinkedSessions(t.Context(), "box", "github.com", "team/repo", []int{42}); err == nil || got != nil {
		t.Fatalf("before sync: links=%+v err=%v", got, err)
	}
	p.status = platforms.PRSidebarReady
	if got, err := s.sidebarPRLinkedSessions(t.Context(), "box", "github.com", "team/repo", []int{42}); err != nil || got == nil || len(got) != 0 {
		t.Fatalf("after empty sync: links=%+v err=%v", got, err)
	}
	p.links = []platforms.PullRequestSidebarLink{{SessionID: "s1", Title: "Remote work", Directory: "/box", Remote: forge.Remote{Host: "github.com", Repo: "team/repo"}, Number: 42}}
	want := []projectforge.SessionRef{{Platform: "r-box:fake", SessionID: "s1", Title: "Remote work", Directory: "/box"}}
	if got, err := s.sidebarPRLinkedSessions(t.Context(), "box", "github.com", "team/repo", []int{42}); err != nil || !reflect.DeepEqual(got[42], want) {
		t.Fatalf("synced link: links=%+v err=%v", got, err)
	}
}

func TestRemotePRSidebarListDistinguishesPendingAndDisconnected(t *testing.T) {
	s, _, _ := identityHTTPFixture(t)
	id := eventCatalogueRow(t, s, "box", "source")
	mux := http.NewServeMux()
	s.prWorkflowModule().Routes(moduleRouter{s: s, mux: mux})
	for _, tc := range []struct {
		name, query, body string
		status            platforms.PullRequestSidebarStatus
		code              int
	}{
		{"pending", "&snapshot=true", `{"pullRequests":[],"snapshotStatus":"pending"}`, platforms.PRSidebarPending, http.StatusOK},
		{"pending refresh", "&refresh=true", `{"pullRequests":[],"snapshotStatus":"pending"}`, platforms.PRSidebarPending, http.StatusOK},
		{"unsupported", "&snapshot=true", `{"pullRequests":[],"snapshotStatus":"unsupported"}`, platforms.PRSidebarUnsupported, http.StatusOK},
		{"ready empty", "&snapshot=true", `{"pullRequests":[]}`, platforms.PRSidebarReady, http.StatusOK},
		{"disconnected", "&snapshot=true", "PR sidebar links unavailable", platforms.PRSidebarUnavailable, http.StatusServiceUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.status != platforms.PRSidebarUnavailable {
				p := &prSidebarSnapshotPlatform{fakePlatform: &fakePlatform{PlatformID: "r-box:claudecode"}, status: tc.status}
				s.registry.Register(p)
				t.Cleanup(func() { s.registry.Unregister(p.ID()) })
			}
			req := httptest.NewRequest(http.MethodGet, "/api/session/"+id+"/pull-requests?platform=r-box:claudecode&sidebar=1"+tc.query, nil)
			req.RemoteAddr = "127.0.0.1:12345"
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, req)
			if w.Code != tc.code || !strings.Contains(w.Body.String(), tc.body) {
				t.Fatalf("got %d %s; want %d containing %s", w.Code, w.Body, tc.code, tc.body)
			}
		})
	}
}

func TestPRLinkedSessionsOwnerScopeAndOrder(t *testing.T) {
	s, reg := newSessionsTestServer(t)
	for _, platform := range []string{"z-local", "a-local", "r-box:fake"} {
		reg.Register(&fakePlatform{PlatformID: platform})
		seedPRWatch(t, s, platform, platform+"-s2", false)
		seedPRWatch(t, s, platform, platform+"-s1", false)
	}
	got, err := s.prLinkedSessions(t.Context(), "local", "github.com", "team/repo", []int{42})
	want := []projectforge.SessionRef{{Platform: "a-local", SessionID: "a-local-s1"}, {Platform: "a-local", SessionID: "a-local-s2"}, {Platform: "z-local", SessionID: "z-local-s1"}, {Platform: "z-local", SessionID: "z-local-s2"}}
	if err != nil || !reflect.DeepEqual(got[42], want) {
		t.Fatalf("links=%+v err=%v", got, err)
	}
	if _, err := s.prLinkedSessions(t.Context(), "box", "github.com", "team/repo", []int{42}); err == nil {
		t.Fatal("remote without workflow support fell back to hub state")
	}
}
