package server

import (
	"net/http"
	"net/http/httptest"
	"testing"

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
