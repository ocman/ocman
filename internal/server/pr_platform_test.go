package server

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/platforms/owned"
	"github.com/ocman/ocman/internal/sessioncatalog"
	"github.com/ocman/ocman/internal/state"
	"github.com/ocman/ocman/internal/statev2/statev2test"
)

// namedConnectionServer serves the fixture session through the named
// connection cnx_work, as after its native platform key was migrated.
func namedConnectionServer(t *testing.T) (*Server, string) {
	t.Helper()
	s, native, id := identityHTTPFixture(t)
	catalogue, err := sessioncatalog.New(s.stateDB)
	if err != nil {
		t.Fatal(err)
	}
	adapter, err := owned.New(t.Context(), &historyTestPlatform{fakePlatform: native}, catalogue, statev2test.Open(t), "owner")
	if err != nil {
		t.Fatal(err)
	}
	s.registry.Unregister("test")
	if err := s.registry.RegisterConnection("cnx_work", adapter); err != nil {
		t.Fatal(err)
	}
	if err := s.registry.EnableCanonicalSessions(); err != nil {
		t.Fatal(err)
	}
	s.registry.SetSourceResolver(func(_ context.Context, owner, kind, source string) (platforms.ID, error) {
		if owner == "owner" && kind == "test" && source == "source" {
			return "cnx_work", nil
		}
		return "", platforms.ErrNotFound
	})
	return s, id
}

// A link saved before its connection was named still belongs to the session on
// that connection: the platform comes from the session, not from the link.
func TestPRLinkFollowsSessionToNamedConnection(t *testing.T) {
	s, id := namedConnectionServer(t)
	payload := `{"platform":"test","sessionId":"` + id + `","directory":"/repo","remoteId":"local","remote":{"host":"forge","repo":"o/r"},"number":7,"watching":true}`
	if _, err := s.stateDB.SQL().Exec(`INSERT INTO session_pull_request VALUES(?,'forge','o/r',7,?)`, id, payload); err != nil {
		t.Fatal(err)
	}
	links, err := s.prWorkflowModule().LinkedSessions(t.Context(), "cnx_work", "forge", "o/r")
	if err != nil || len(links) != 1 || links[0].SessionID != id {
		t.Errorf("linked sessions = %+v, %v", links, err)
	}
	counts, err := s.prWorkflowModule().BackgroundCounts(t.Context())
	if err != nil || counts[state.Key{Platform: "cnx_work", SessionID: id}] != 1 {
		t.Errorf("background counts = %v, %v", counts, err)
	}
}

func TestPRTargetResolvesOmittedPlatform(t *testing.T) {
	s, id := namedConnectionServer(t)
	s.registry.Unregister("cnx_work")
	if err := s.registry.RegisterConnection("cnx_work", canonicalFake{&fakePlatform{PlatformID: "test", SessionFn: func(id string) (*platforms.SessionDetail, error) {
		return &platforms.SessionDetail{Session: &db.Session{ID: id, Directory: "/repo"}}, nil
	}}}); err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	target, ok := s.prTarget(w, httptest.NewRequest(http.MethodGet, "/", nil), id)
	if !ok || target.Platform != "cnx_work" || target.SessionID != id || target.RemoteID != "local" {
		t.Fatalf("target = %+v, %d %s", target, w.Code, w.Body)
	}

	// A session of a disconnected machine reports its owner, not a missing session.
	const remoteID = "ocm_22222222-2222-4222-8222-222222222222"
	catalogue, err := sessioncatalog.New(s.stateDB)
	if err != nil {
		t.Fatal(err)
	}
	if err := catalogue.MirrorCanonical(t.Context(), sessioncatalog.Session{ID: remoteID, OwnerID: "box", Platform: "opencode", SourceKey: "src", Origin: sessioncatalog.User, CreationState: sessioncatalog.Ready}); err != nil {
		t.Fatal(err)
	}
	w = httptest.NewRecorder()
	if _, ok := s.prTarget(w, httptest.NewRequest(http.MethodGet, "/", nil), remoteID); ok || w.Code != http.StatusServiceUnavailable {
		t.Fatalf("disconnected owner: ok=%v %d %s", ok, w.Code, w.Body)
	}
}

func TestPRPlatformReportsUnreadableCatalogue(t *testing.T) {
	s, id := namedConnectionServer(t)
	s.canonicalRow = func(context.Context, string) (sessioncatalog.Session, error) {
		return sessioncatalog.Session{}, errors.New("catalogue unreadable")
	}
	w := httptest.NewRecorder()
	if _, ok := s.prTarget(w, httptest.NewRequest(http.MethodGet, "/", nil), id); ok || w.Code != http.StatusInternalServerError {
		t.Fatalf("ok=%v %d %s", ok, w.Code, w.Body)
	}
}

// Resolving a platform never mistakes a session for one of a local connection.
func TestPRPlatformWithoutAConnection(t *testing.T) {
	s, id := namedConnectionServer(t)
	check := func(id, want string) {
		t.Helper()
		if got, err := s.prPlatform(t.Context(), id); err != nil || got != want {
			t.Errorf("platform of %s = %q, %v; want %q", id, got, err, want)
		}
	}
	check(id, "cnx_work")
	check("ocm_33333333-3333-4333-8333-333333333333", "")
	s.canonicalRow = func(_ context.Context, id string) (sessioncatalog.Session, error) {
		return sessioncatalog.Session{ID: id, OwnerID: "box", Platform: "test", SourceKey: "source"}, nil
	}
	check(id, "r-box:test")
	s.canonicalRow = nil
	s.registry.SetSourceResolver(nil)
	s.registry.Unregister("cnx_work")
	check(id, "")
	if _, err := s.stateDB.SQL().Exec(`INSERT INTO session_segment(root,seq,binding,platform,start_count) VALUES(?,0,?,'cnx_other',0)`, id, id); err != nil {
		t.Fatal(err)
	}
	check(id, "cnx_other")
}

// A connection lookup that fails is not a missing connection: links and counts
// must report it instead of leaving the session out.
func TestPRPlatformReportsFailedConnectionLookup(t *testing.T) {
	s, id := namedConnectionServer(t)
	s.registry.Unregister("cnx_work")
	unreadable := errors.New("connections unreadable")
	for _, tc := range []struct{ resolver, want error }{
		{unreadable, unreadable},
		{platforms.ErrNotFound, nil},
		{platforms.ErrPlatformUnreachable, nil},
		{nil, nil}, // resolved, but the connection is disabled
	} {
		s.registry.SetSourceResolver(func(context.Context, string, string, string) (platforms.ID, error) { return "cnx_work", tc.resolver })
		if got, err := s.prPlatform(t.Context(), id); got != "" || !errors.Is(err, tc.want) {
			t.Errorf("resolver error %v: platform %q, %v; want %v", tc.resolver, got, err, tc.want)
		}
	}
}
