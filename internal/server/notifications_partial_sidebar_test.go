package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
)

type failedNotificationSidebar struct{ *remoteCompactTestPlatform }

func (p *failedNotificationSidebar) SidebarSessions(context.Context, platforms.SidebarQuery) ([]db.Session, error) {
	return nil, errors.New("remote unavailable")
}

func TestBrowserNotificationsKeepHealthyCompactRowsWhenRemoteFails(t *testing.T) {
	s, reg := newSessionsTestServer(t)
	reg.Register(&compactTestPlatform{fakePlatform: &fakePlatform{PlatformID: "local", SessionsFn: func(context.Context, string, int64) ([]db.Session, error) {
		t.Fatal("notification reader fell back to the native session list")
		return nil, nil
	}}, rows: []db.Session{{ID: "healthy", Platform: "local", Status: db.StatusWaiting, UnreadCount: 1, TimeUpdated: 100}}})
	reg.Register(&failedNotificationSidebar{remoteCompactTestPlatform: &remoteCompactTestPlatform{fakePlatform: &fakePlatform{PlatformID: "r-failed:local"}}})
	rows, err := s.notificationSessionRows(t.Context(), 0, 500)
	if err != nil || len(rows) != 1 || rows[0].ID != "healthy" {
		t.Fatalf("one failed remote suppressed healthy browser notifications: %+v %v", rows, err)
	}
	w := httptest.NewRecorder()
	s.handleSessionsNotify(w, httptest.NewRequest(http.MethodGet, "/api/sessions/notify", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("browser notification endpoint failed: %d %s", w.Code, w.Body.String())
	}
	if _, err := s.pushSnapshot(t.Context()); err == nil {
		t.Fatal("push delivery accepted an incomplete owner snapshot")
	}
}

type interruptedSidebar struct {
	*pushProbePlatform
	interrupt func()
}

func (p *interruptedSidebar) SidebarSessions(ctx context.Context, q platforms.SidebarQuery) ([]db.Session, error) {
	if p.interrupt != nil {
		p.interrupt()
	}
	return p.pushProbePlatform.SidebarSessions(ctx, q)
}

func TestPushSessionsReadExcludesUnknownSessions(t *testing.T) {
	t.Run("beyond the page", func(t *testing.T) {
		s, reg := newSessionsTestServer(t)
		p := newPushProbePlatform("r-owner:fake")
		reg.Register(p)
		now := time.Now().UnixMilli()
		for i := range 500 {
			p.SessionList = append(p.SessionList, db.Session{ID: fmt.Sprintf("s%d", i), Status: db.StatusBusy, TimeUpdated: now})
		}
		p.SessionList = append(p.SessionList, db.Session{ID: "asked", Status: db.StatusBusy, PendingQuestion: true, TimeUpdated: now - time.Hour.Milliseconds()})
		if _, err := s.pushSnapshot(t.Context()); err != nil {
			t.Fatal(err)
		}
		if read := s.pushSessionsRead; len(read) != 500 || !read["ocman:r-owner:fake:s0"] || read["ocman:r-owner:fake:asked"] {
			t.Fatalf("read %d sessions, displaced one included: %v", len(read), read["ocman:r-owner:fake:asked"])
		}
	})
	for name, reconnect := range map[string]bool{"owner left during the check": false, "owner reconnected during the check": true} {
		t.Run(name, func(t *testing.T) {
			s, reg := newSessionsTestServer(t)
			p := &interruptedSidebar{pushProbePlatform: newPushProbePlatform("r-owner:fake")}
			p.SessionList = []db.Session{{ID: "finished", Status: db.StatusWaiting, TimeUpdated: time.Now().UnixMilli()}}
			reg.Register(p)
			if _, err := s.pushSnapshot(t.Context()); err != nil || !s.pushSessionsRead["ocman:r-owner:fake:finished"] {
				t.Fatalf("connected owner not read: %v, %v", s.pushSessionsRead, err)
			}
			p.interrupt = func() {
				reg.Unregister("r-owner:fake")
				if reconnect {
					reg.Register(newPushProbePlatform("r-owner:fake"))
				}
			}
			if _, err := s.pushSnapshot(t.Context()); err != nil {
				t.Fatal(err)
			}
			if len(s.pushSessionsRead) != 0 {
				t.Fatalf("interrupted owner counted as read: %v", s.pushSessionsRead)
			}
		})
	}
}
