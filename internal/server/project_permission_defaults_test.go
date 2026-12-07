package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/projectsmod"
)

func TestStartProjectPermissionUnreadableDefaults(t *testing.T) {
	for _, raw := range []string{`{broken`, `{"permissionMode":"unknown"}`} {
		srv, reg := startTestServer(t, nil)
		reg.Register(&fakePlatform{PlatformID: "opencode", CreateSessionFn: func(platforms.CreateSessionRequest) (*platforms.CreateSessionResponse, error) {
			t.Fatal("created a session with unreadable permissions")
			return nil, nil
		}})
		if err := srv.stateDB.SetSetting(t.Context(), projectsmod.DefaultsKey("/repo", "local"), raw); err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		srv.sessionLifecycleModule().HandleStartSession(w, httptest.NewRequest(http.MethodPost, "/api/sessions/start", strings.NewReader(`{"directory":"/repo"}`)))
		if w.Code != http.StatusInternalServerError {
			t.Fatalf("status %d: %s", w.Code, w.Body.String())
		}
	}
}
