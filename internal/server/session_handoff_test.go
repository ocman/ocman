package server

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/sessionhandoff"
)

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
