package server

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	log "github.com/sirupsen/logrus"
	logtest "github.com/sirupsen/logrus/hooks/test"

	"github.com/ocman/ocman/internal/httpx"
	"github.com/ocman/ocman/internal/platforms"
)

func captureLogs(t *testing.T) *logtest.Hook {
	t.Helper()
	oldHooks := log.StandardLogger().ReplaceHooks(make(log.LevelHooks))
	t.Cleanup(func() { log.StandardLogger().ReplaceHooks(oldHooks) })
	return logtest.NewGlobal()
}

// serveProduction serves req through the handler chain of StartOnListener.
func serveProduction(t *testing.T, s *Server, req *http.Request) *httptest.ResponseRecorder {
	t.Helper()
	req.RemoteAddr = "127.0.0.1:12345"
	req.Header.Set("Accept-Encoding", "gzip")
	w := httptest.NewRecorder()
	withRequestTiming(withOTel(withGzip(s.withSessionReadiness(mustRoutes(t, s))))).ServeHTTP(w, req)
	return w
}

func assertLogged(t *testing.T, hook *logtest.Hook, message string, want log.Fields) {
	t.Helper()
	for _, entry := range hook.AllEntries() {
		if entry.Message != message {
			continue
		}
		for key, value := range want {
			if entry.Data[key] != value {
				t.Errorf("%q logged %s = %v, want %v (%v)", message, key, entry.Data[key], value, entry.Data)
			}
		}
		return
	}
	t.Errorf("%q was not logged: %v", message, hook.AllEntries())
}

func TestDraftArchiveFailureNamesSession(t *testing.T) {
	s, reg := newSessionsTestServer(t)
	const id = "ocm_01234567-89ab-4cde-8fab-0123456789ab"
	reg.Register(&fakePlatform{PlatformID: "test", SessionFn: func(string) (*platforms.SessionDetail, error) {
		return nil, errors.New("adapter failed")
	}})
	if _, err := s.stateDB.SQL().Exec(`INSERT INTO conversation_draft(id,metadata,phase,request,created_at) VALUES(?,'{}','ready','{"platform":"test"}',1)`, id); err != nil {
		t.Fatal(err)
	}
	hook := captureLogs(t)
	w := serveProduction(t, s, httptest.NewRequest(http.MethodPost, "/api/session-drafts/"+id+"/archive", nil))
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d %s", w.Code, w.Body)
	}
	want := log.Fields{"session_id": id, "platform": "test", "draft_phase": "ready", "route": "POST /api/session-drafts/{id}/archive"}
	assertLogged(t, hook, "reading archive watermark", want)
	assertLogged(t, hook, "request failed", want)
}

// A settings route adds a response wrapper of its own.
func TestResponseWrappersKeepLogFields(t *testing.T) {
	s, _ := newSessionsTestServer(t)
	hook := captureLogs(t)
	h := withRequestTiming(withOTel(withGzip(s.invalidateSessionWrites(s.settingsHandler(func(w http.ResponseWriter, _ *http.Request) {
		httpx.AddLogFields(w, log.Fields{"directory": "/repo"})
		httpx.ServerError(w, "saving setting", errors.New("disk full"))
	})))))
	req := httptest.NewRequest(http.MethodPost, "/api/settings/x", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	h.ServeHTTP(httptest.NewRecorder(), req)
	assertLogged(t, hook, "saving setting", log.Fields{"directory": "/repo"})
	assertLogged(t, hook, "request failed", log.Fields{"directory": "/repo", "status": http.StatusInternalServerError})
}

func TestSessionReadFailureNamesSessionAndPlatform(t *testing.T) {
	s, reg := newSessionsTestServer(t)
	fail := errors.New("adapter failed")
	reg.Register(&fakePlatform{PlatformID: "test", SessionFn: func(string) (*platforms.SessionDetail, error) { return nil, fail }})
	hook := captureLogs(t)
	w := serveProduction(t, s, httptest.NewRequest(http.MethodGet, "/api/session/s1/export.md?platform=test", nil))
	if w.Code != http.StatusBadGateway {
		t.Fatalf("status = %d %s", w.Code, w.Body)
	}
	assertLogged(t, hook, "exporting session", log.Fields{"session_id": "s1", "platform": "test", "route": "GET /api/session/{id}/export.md", log.ErrorKey: fail})

	// Expected conditions log no line of their own, but say why on the failure line.
	hook.Reset()
	fail = platforms.ErrPlatformUnreachable
	serveProduction(t, s, httptest.NewRequest(http.MethodGet, "/api/session/s1/export.md?platform=test", nil))
	if entries := hook.AllEntries(); len(entries) != 1 {
		t.Fatalf("want one line, got %v", entries)
	}
	assertLogged(t, hook, "request failed", log.Fields{"session_id": "s1", "platform": "test", log.ErrorKey: fail})
}
