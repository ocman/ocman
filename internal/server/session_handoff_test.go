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
	request := func(method, platform string, want int) {
		t.Helper()
		r := httptest.NewRequest(method, "/api/session/"+root+"?platform="+platform, nil)
		r.SetPathValue("id", root)
		w := httptest.NewRecorder()
		handler(w, r)
		if w.Code != want {
			t.Fatalf("%s: %d %s", method, w.Code, w.Body.String())
		}
	}
	request(http.MethodGet, "old", http.StatusNoContent)
	request(http.MethodPost, "old", http.StatusConflict)
	request(http.MethodPost, "test", http.StatusNoContent)
	release, ok := s.handoffModule().Lock(root)
	if !ok {
		t.Fatal("lock not released")
	}
	defer release()
	request(http.MethodPost, "test", http.StatusConflict)
}
