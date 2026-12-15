package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/platforms/owned"
	"github.com/ocman/ocman/internal/sessioncatalog"
	"github.com/ocman/ocman/internal/sessionhandoff"
	"github.com/ocman/ocman/internal/state/statetest"
	"github.com/ocman/ocman/internal/statev2/statev2test"
)

func TestMCPHandoffLookupCancellationReleasesLock(t *testing.T) {
	s, _ := canonicalHTTPFixture(t)
	const root = "ocm_00000000-0000-4000-8000-000000000001"
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	svc := sessionMCPService{server: s}
	if _, err := svc.SendSessionMessage(ctx, "test", root, "hello"); err == nil {
		t.Fatal("expected cancellation")
	}
	release, ok := s.handoffModule().Lock(root)
	if !ok {
		t.Fatal("leaked conversation lock")
	}
	release()
}

func TestSwitchedMCPListToGet(t *testing.T) {
	core := statetest.Open(t, ModuleSchemas()...)
	cat, err := sessioncatalog.New(core)
	if err != nil {
		t.Fatal(err)
	}
	native := &canonicalMetadataNative{fakePlatform: &fakePlatform{PlatformID: "opencode", SessionList: []db.Session{{ID: "native", Directory: "/repo"}}}}
	history := statev2test.Open(t)
	adapter, err := owned.New(t.Context(), native, cat, history, "owner")
	if err != nil {
		t.Fatal(err)
	}
	reg := platforms.NewRegistry()
	reg.Register(adapter)
	if err := reg.EnableCanonicalSessions(); err != nil {
		t.Fatal(err)
	}
	s := New(nil, core, "127.0.0.1:0", reg, nil).WithConversationHistory(history, "owner")
	ingestHistory(t, s, history, 1)
	row, err := cat.FindBinding(t.Context(), sessioncatalog.Binding{OwnerID: "owner", Platform: "opencode", SourceKey: "source", NativeID: "native"})
	if err != nil {
		t.Fatal(err)
	}
	const root = "ocm_00000000-0000-4000-8000-000000000001"
	if _, err := core.SQL().Exec(`INSERT INTO session_segment(root,seq,binding,platform,start_count,end_count) VALUES(?,0,?,'old',0,0),(?,1,?,'opencode',0,NULL)`, root, root, root, row.ID); err != nil {
		t.Fatal(err)
	}
	svc := sessionMCPService{server: s}
	rows, err := svc.ListSessions(t.Context(), "")
	if err != nil || len(rows) != 1 || rows[0].ID != root {
		t.Fatal(rows, err)
	}
	d, err := svc.GetSession(t.Context(), rows[0].Platform, rows[0].ID, 10)
	if err != nil || d.Session.ID != root {
		t.Fatalf("list-to-get: %v %v", d, err)
	}
	if _, err := svc.GetSession(t.Context(), "r-other:opencode", root, 10); err == nil {
		t.Fatal("wrong owner admitted")
	}
}

func TestMCPHandoffListToSend(t *testing.T) {
	s, reg := newSessionsTestServer(t)
	const root = "ocm_00000000-0000-4000-8000-000000000001"
	const binding = "ocm_00000000-0000-4000-8000-000000000002"
	reg.Register(&fakePlatform{PlatformID: "old", SessionList: []db.Session{{ID: root}}})
	reg.Register(&fakePlatform{PlatformID: "test", SessionList: []db.Session{{ID: binding}}})
	if _, err := s.stateDB.SQL().Exec(`INSERT INTO session_segment(root,seq,binding,platform,start_count,end_count) VALUES(?,0,?,'old',0,1),(?,1,?,'test',0,NULL)`, root, root, root, binding); err != nil {
		t.Fatal(err)
	}
	svc := sessionMCPService{server: s}
	rows, err := svc.ListSessions(t.Context(), "")
	if err != nil || len(rows) != 1 || rows[0].ID != root || rows[0].Platform != "test" {
		t.Fatalf("unexpected rows: %+v %v", rows, err)
	}
	_, route, id, public, release, err := svc.activeBinding(t.Context(), rows[0].Platform, rows[0].ID)
	defer release()
	if err != nil || route != "test" || id != binding || public != root {
		t.Fatal(route, id, public, err)
	}
}

func TestSwitchedConversationRoutesStableID(t *testing.T) {
	s, binding := canonicalHTTPFixture(t)
	const root = "ocm_00000000-0000-4000-8000-000000000001"
	_, err := s.stateDB.SQL().Exec(`INSERT INTO session_segment(root,seq,binding,platform,start_count,end_count,pending) VALUES(?,0,?,'old',0,1,''),(?,1,?,'test',0,NULL,'history')`, root, root, root, binding)
	if err != nil {
		t.Fatal(err)
	}
	handler := s.withOwnedSessionPath(func(w http.ResponseWriter, r *http.Request) {
		if r.PathValue("id") != binding || r.URL.Query().Get("platform") != "test" || sessionhandoff.Current(r.Context()).Pending != "history" || w.Header().Get("X-Ocman-Session-ID") != root {
			t.Fatalf("wrong binding: %s %s %v", r.PathValue("id"), r.URL, w.Header())
		}
		w.WriteHeader(http.StatusNoContent)
	})
	request := func(method, platform string, want int, id ...string) {
		t.Helper()
		target := root
		if len(id) > 0 {
			target = id[0]
		}
		r := httptest.NewRequest(method, "/api/session/"+target+"?platform="+platform, nil)
		r.SetPathValue("id", target)
		w := httptest.NewRecorder()
		handler(w, r)
		if w.Code != want {
			t.Fatalf("%s: %d %s", method, w.Code, w.Body.String())
		}
	}
	request(http.MethodGet, "old", http.StatusNoContent)
	request(http.MethodGet, "r-missing:old", http.StatusServiceUnavailable)
	request(http.MethodPost, "old", http.StatusConflict)
	request(http.MethodPost, "test", http.StatusNoContent)
	// A stale link to an execution reads the conversation it belongs to.
	request(http.MethodGet, "test", http.StatusNoContent, binding)
	request(http.MethodPost, "test", http.StatusConflict, binding)
	release, ok := s.handoffModule().Lock(root)
	if !ok {
		t.Fatal("lock not released")
	}
	defer release()
	request(http.MethodPost, "test", http.StatusConflict)
}

func TestSwitchedEventsAndPins(t *testing.T) {
	s, reg := newSessionsTestServer(t)
	root, binding := "ocm_00000000-0000-4000-8000-000000000001", "ocm_00000000-0000-4000-8000-000000000002"
	p := &compactTestPlatform{fakePlatform: &fakePlatform{PlatformID: "test"}, rows: []db.Session{{ID: root, Platform: "old"}, {ID: binding, Platform: "test"}}}
	reg.Register(p)
	if _, err := s.stateDB.SQL().Exec(`INSERT INTO session_segment(root,seq,binding,platform,start_count,end_count) VALUES(?,0,?,'old',0,1),(?,1,?,'test',0,NULL)`, root, root, root, binding); err != nil {
		t.Fatal(err)
	}
	if err := s.stateDB.PinSession(t.Context(), "old", root); err != nil {
		t.Fatal(err)
	}
	rows, err := s.sidebarSessionRows(t.Context(), platforms.SidebarQuery{Sticky: true, Limit: 1}, true)
	if err != nil || len(rows) != 1 || !rows[0].Pinned || p.query.Limit < 2 {
		t.Errorf("pin or page lost: %v %v %d", len(rows), err, p.query.Limit)
	}
	for _, event := range []string{"ocman.session.changed", "ocman.queue.updated"} {
		if _, ok := s.publicSessionEvent(event, []byte(`{"sessionID":"`+root+`","session":{"id":"`+root+`"}}`)); ok {
			t.Errorf("retired %s published", event)
		}
		if data, ok := s.publicSessionEvent(event, []byte(`{"sessionID":"`+binding+`"}`)); !ok || !strings.Contains(string(data), root) {
			t.Errorf("unprojected %s: %s", event, data)
		}
	}
}

func TestSwitchedConversationSendCarriesContextOnce(t *testing.T) {
	srv, reg := newSessionsTestServer(t)
	const root = "ocm_00000000-0000-4000-8000-000000000001"
	const binding = "ocm_00000000-0000-4000-8000-000000000002"
	var sent []string
	reg.Register(&fakePlatform{PlatformID: "test", SessionFn: func(id string) (*platforms.SessionDetail, error) {
		return &platforms.SessionDetail{Session: &db.Session{ID: id, Directory: "/repo"}}, nil
	}, SendMessageFn: func(req platforms.SendMessageRequest) error { sent = append(sent, req.Message); return nil }})
	if _, err := srv.stateDB.SQL().Exec(`INSERT INTO session_segment(root,seq,binding,platform,start_count,end_count,pending) VALUES(?,0,?,'old',0,1,''),(?,1,?,'test',0,NULL,'history ')`, root, root, root, binding); err != nil {
		t.Fatal(err)
	}
	send := func(message string) error {
		a, err := srv.handoffModule().Active(t.Context(), root)
		if err != nil {
			t.Fatal(err)
		}
		return srv.sendNow(sessionhandoff.WithSegment(t.Context(), a), "test", platforms.SendMessageRequest{SessionID: binding, Message: message})
	}
	_ = send(" ")
	if a, _ := srv.handoffModule().Active(t.Context(), root); a.Pending != "history " {
		t.Fatalf("blank send consumed context: %+v", a)
	}
	for _, message := range []string{"first", "second"} {
		if err := send(message); err != nil {
			t.Fatal(err)
		}
	}
	if n := len(sent); n < 2 || sent[n-2] != "history first" || sent[n-1] != "second" {
		t.Fatalf("sent = %q", sent)
	}

	// A stream keeps serving only while its execution is the active one.
	a, _ := srv.handoffModule().Active(t.Context(), root)
	if !srv.streamExecutionCurrent(t.Context()) || !srv.streamExecutionCurrent(sessionhandoff.WithSegment(t.Context(), a)) {
		t.Fatal("active execution reported retired")
	}
	if srv.streamExecutionCurrent(sessionhandoff.WithSegment(t.Context(), sessionhandoff.Segment{Root: root, Binding: root})) {
		t.Fatal("retired execution reported current")
	}
}
