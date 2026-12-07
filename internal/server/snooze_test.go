package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/state"
	"github.com/ocman/ocman/internal/state/statetest"
)

func TestSnoozeSessionValidation(t *testing.T) {
	registry := platforms.NewRegistry()
	registry.Register(&fakePlatform{PlatformID: "opencode"})
	srv := &Server{stateDB: statetest.Open(t, ModuleSchemas()...), registry: registry}
	mux := http.NewServeMux()
	srv.snoozeModule().Routes(moduleRouter{s: srv, mux: mux})
	for _, body := range []string{
		`{`,
		`{"platform":"opencode","sessionId":"s1","until":1}`,
		`{"platform":"opencode","sessionId":"../bad","until":9999999999999}`,
		`{"platform":"missing","sessionId":"s1","until":9999999999999}`,
	} {
		response := httptest.NewRecorder()
		mux.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/api/session/snooze", strings.NewReader(body)))
		if response.Code != http.StatusBadRequest {
			t.Fatalf("%s: %d", body, response.Code)
		}
	}
}

func TestSnoozedSessionsOutsideWindow(t *testing.T) {
	srv, registry := newSessionsTestServer(t)
	until := time.Now().Add(time.Hour).UnixMilli()
	for _, owner := range []string{"opencode", "r-box:opencode"} {
		row := mkSession(owner, "old", owner, 1)
		row.Directory = map[string]string{"opencode": "/a", "r-box:opencode": "/b"}[owner]
		registry.Register(&summaryPlatform{fakePlatform: fakePlatform{PlatformID: owner}, row: row})
		if err := srv.stateDB.SnoozeSession(t.Context(), owner, "old", until); err != nil {
			t.Fatal(err)
		}
	}
	rr := httptest.NewRecorder()
	srv.handleSessions(rr, httptest.NewRequest(http.MethodGet, "/api/sessions?since=10000&limit=0", nil))
	var rows []db.Session
	mustUnmarshal(t, rr.Body.Bytes(), &rows)
	if rr.Code != http.StatusOK || len(rows) != 2 {
		t.Fatalf("missing old snoozed rows: %d %s", rr.Code, rr.Body)
	}
	for _, row := range rows {
		if row.SnoozedUntil != until || row.Pinned {
			t.Fatalf("wrong snooze metadata: %+v", row)
		}
	}
	for _, dir := range []string{"/a", "/b", "/missing"} {
		rr := httptest.NewRecorder()
		srv.handleSessions(rr, httptest.NewRequest(http.MethodGet, "/api/sessions?since=10000&limit=0&dir="+dir, nil))
		var rows []db.Session
		mustUnmarshal(t, rr.Body.Bytes(), &rows)
		want := 1
		if dir == "/missing" {
			want = 0
		}
		if rr.Code != http.StatusOK || len(rows) != want || want == 1 && rows[0].Directory != dir {
			t.Fatalf("wrong directory scope for %s: %d %s", dir, rr.Code, rr.Body)
		}
	}
}

func TestSnoozeActivityDoesNotResurface(t *testing.T) {
	srv := &Server{stateDB: statetest.Open(t, ModuleSchemas()...), registry: platforms.NewRegistry()}
	if err := srv.stateDB.SetSetting(t.Context(), archiveResurfaceKey, "activity"); err != nil {
		t.Fatal(err)
	}
	if err := srv.stateDB.SnoozeSession(t.Context(), "fake", "s1", time.Now().Add(time.Hour).UnixMilli()); err != nil {
		t.Fatal(err)
	}
	for _, apply := range []func(context.Context, []db.Session) error{srv.applySessionState, srv.applySessionStateReadOnly, srv.applyNotifySessionState} {
		sessions := []db.Session{{ID: "s1", Platform: "fake", TimeUpdated: time.Now().Add(24 * time.Hour).UnixMilli(), Status: db.StatusDone}}
		if err := apply(t.Context(), sessions); err != nil {
			t.Fatal(err)
		}
		archivedSessions, err := srv.stateDB.ArchivedSessions(t.Context())
		_, archived := archivedSessions[state.Key{Platform: "fake", SessionID: "s1"}]
		if err != nil || !archived {
			t.Fatalf("activity cancelled snooze: %v %v", archived, err)
		}
	}
}

func TestOpenPreservesSnooze(t *testing.T) {
	for _, owner := range []string{"opencode", "r-box:opencode"} {
		t.Run(owner, func(t *testing.T) {
			srv, registry := newSessionsTestServer(t)
			registry.Register(&fakePlatform{PlatformID: owner, SessionFn: func(string) (*platforms.SessionDetail, error) {
				return &platforms.SessionDetail{Session: &db.Session{ID: "s1", Platform: owner, Directory: "/src/foo"}}, nil
			}})
			until := time.Now().Add(time.Hour).UnixMilli()
			if err := srv.stateDB.SnoozeSession(t.Context(), owner, "s1", until); err != nil {
				t.Fatal(err)
			}
			rr := httptest.NewRecorder()
			serveSessionRoute(srv.handleSession, rr, httptest.NewRequest(http.MethodGet, "/api/session/s1?platform="+owner, nil))
			if rr.Code != http.StatusOK {
				t.Fatalf("open: %d %s", rr.Code, rr.Body)
			}
			var detail platforms.SessionDetail
			mustUnmarshal(t, rr.Body.Bytes(), &detail)
			if !detail.Session.Archived || detail.Session.SnoozedUntil != until {
				t.Fatalf("open lost snooze metadata: %+v", detail.Session)
			}
			snoozed, err := srv.stateDB.SnoozedSessions(t.Context())
			if err != nil || snoozed[state.Key{Platform: owner, SessionID: "s1"}] != until {
				t.Fatalf("open cancelled snooze: %v %v", snoozed, err)
			}
		})
	}
}
