package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestQueueModuleRoutesThroughServer(t *testing.T) {
	s, _ := newSessionsTestServer(t)
	for _, tc := range []struct {
		method, path, body string
		status             int
	}{
		{http.MethodGet, "/api/session/s1/queue?platform=r-gone:opencode", "", 200},
		{http.MethodDelete, "/api/session/s1/queue/unknown?platform=r-gone:opencode", "", 204},
		{http.MethodPost, "/api/session/s1/queue/unknown/move", `{"direction":1}`, 204},
		{http.MethodGet, "/api/session/bad%20id/queue", "", 400},
		{http.MethodGet, "/api/settings/model-fallthrough", "", 200},
		{http.MethodPost, "/api/session/s1/queue", "", 405},
		{http.MethodGet, "/api/session/s1/queue/q1", "", 405},
		{http.MethodDelete, "/api/session/s1/queue/q1/move", "", 405},
	} {
		rec := httptest.NewRecorder()
		serveRoutes(t, s, rec, httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body)))
		if rec.Code != tc.status {
			t.Errorf("%s %s: %d %s", tc.method, tc.path, rec.Code, rec.Body)
		}
	}
	s.auth = newTestAuth(t, "secret")
	for _, path := range []string{"/api/session/s1/queue", "/api/settings/model-fallthrough"} {
		rec := httptest.NewRecorder()
		serveRoutes(t, s, rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("unguarded %s: %d", path, rec.Code)
		}
	}
}
