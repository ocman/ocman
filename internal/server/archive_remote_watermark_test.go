package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/module/moduletest"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/state"
)

func TestArchiveCompletedRemoteSetupUsesOwnerWatermark(t *testing.T) {
	s, reg := newSessionsTestServer(t)
	const id = "ocm_01234567-89ab-4cde-8fab-0123456789ab"
	const platform = "r-box:test"
	reg.Register(&fakePlatform{PlatformID: platform, SessionFn: func(string) (*platforms.SessionDetail, error) {
		return &platforms.SessionDetail{Session: &db.Session{ID: id, Platform: platform, TimeUpdated: 101, Status: db.StatusDone}}, nil
	}})
	if _, err := s.stateDB.SQL().Exec(`INSERT INTO conversation_draft(id,metadata,phase,request,created_at) VALUES(?,'{}','ready',?,1)`, id, `{"platform":"r-box:test"}`); err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	moduletest.Mount(s.sessionLifecycleModule()).ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/session-drafts/"+id+"/archive", nil))
	if w.Code != http.StatusNoContent {
		t.Fatal(w.Code, w.Body.String())
	}
	rows := []db.Session{{ID: id, Platform: platform, TimeUpdated: 101, Status: db.StatusDone}}
	if err := s.applyNotifySessionState(t.Context(), rows); err != nil {
		t.Fatal(err)
	}
	if !rows[0].Archived {
		raw, _ := json.Marshal(rows)
		t.Fatalf("completed remote setup resurfaced without new activity: %s", raw)
	}
}

func TestArchiveFailedDraftWithoutStoredHistorySucceeds(t *testing.T) {
	s, reg := newSessionsTestServer(t)
	const id = "ocm_01234567-89ab-4cde-8fab-0123456789ac"
	const platform = "antigravity"
	reg.Register(&fakePlatform{PlatformID: platform, SessionFn: func(string) (*platforms.SessionDetail, error) {
		return nil, platforms.ErrHistoryUnavailable
	}})
	if _, err := s.stateDB.SQL().Exec(`INSERT INTO conversation_draft(id,metadata,phase,request,result,error,error_version,created_at) VALUES(?,'{}','failed',?,?,'unsupported',1,1)`,
		id, `{"platform":"antigravity"}`, `{"sessionId":"`+id+`"}`); err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	moduletest.Mount(s.sessionLifecycleModule()).ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/session-drafts/"+id+"/archive", nil))
	if w.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want 204 (%s)", w.Code, w.Body.String())
	}
	archived, err := s.stateDB.ArchivedSessions(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if archived[state.Key{Platform: platform, SessionID: id}] <= 0 {
		t.Fatalf("expected archived watermark for %s, got %+v", id, archived)
	}
}

// A bound session whose first prompt never ran is imported as an empty header
// without an update time. It must archive, stay hidden, and resurface on activity.
func TestArchiveDraftWithoutUpdateTime(t *testing.T) {
	for _, phase := range []string{"failed", "interrupted", "ready"} {
		t.Run(phase, func(t *testing.T) {
			s, reg := newSessionsTestServer(t)
			const id = "ocm_01234567-89ab-4cde-8fab-0123456789ad"
			const platform = "antigravity"
			reg.Register(&fakePlatform{PlatformID: platform, SessionFn: func(string) (*platforms.SessionDetail, error) {
				return &platforms.SessionDetail{Session: &db.Session{ID: id, Platform: platform, TimeCreated: 100}}, nil
			}})
			if _, err := s.stateDB.SQL().Exec(`INSERT INTO conversation_draft(id,metadata,phase,request,created_at) VALUES(?,'{}',?,?,1)`,
				id, phase, `{"platform":"antigravity"}`); err != nil {
				t.Fatal(err)
			}
			w := httptest.NewRecorder()
			moduletest.Mount(s.sessionLifecycleModule()).ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/session-drafts/"+id+"/archive", nil))
			if w.Code != http.StatusNoContent {
				t.Fatalf("status = %d, want 204 (%s)", w.Code, w.Body.String())
			}
			// Local archives are clamped to now, so new activity is later than that.
			for _, updated := range []int64{0, time.Now().Add(time.Hour).UnixMilli()} {
				want := updated == 0
				rows := []db.Session{{ID: id, Platform: platform, TimeCreated: 100, TimeUpdated: updated, Status: db.StatusDone}}
				if err := s.applyNotifySessionState(t.Context(), rows); err != nil {
					t.Fatal(err)
				}
				if rows[0].Archived != want {
					t.Fatalf("updated=%d archived=%t, want %t", updated, rows[0].Archived, want)
				}
			}
		})
	}
}

func TestArchiveWatermarkRequiresSession(t *testing.T) {
	s, reg := newSessionsTestServer(t)
	reg.Register(&fakePlatform{PlatformID: "antigravity", SessionFn: func(string) (*platforms.SessionDetail, error) {
		return &platforms.SessionDetail{}, nil
	}})
	if mark, err := s.setupArchiveWatermark(t.Context(), "antigravity", "missing"); err == nil {
		t.Fatalf("watermark = %d, want an error for a missing session", mark)
	}
}
