package sessionlifecycle

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ocman/ocman/internal/module/moduletest"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/sessioncatalog"
	"github.com/ocman/ocman/internal/state/statetest"
)

func TestSetupPending(t *testing.T) {
	if NewModule(Deps{}).SetupPending(t.Context(), draftID) {
		t.Fatal("nil persistence blocked a normal session")
	}
	db := statetest.Open(t, Schema)
	m := NewModule(Deps{DB: db.SQL()})
	if m.SetupPending(t.Context(), "missing") {
		t.Fatal("native-only session blocked")
	}
	for _, phase := range []string{"draft", "accepted", "starting", "delivering", "ready", "failed", "interrupted", "discarded"} {
		if _, err := db.SQL().Exec(`INSERT OR REPLACE INTO conversation_draft(id,metadata,phase,created_at) VALUES(?,'{}',?,1)`, draftID, phase); err != nil {
			t.Fatal(err)
		}
		want := phase == "accepted" || phase == "starting" || phase == "delivering"
		if m.SetupPending(t.Context(), draftID) != want {
			t.Fatal(phase)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if !m.SetupPending(ctx, draftID) {
		t.Fatal("failed setup read did not fail closed")
	}
}

func TestDraftArchiveGuards(t *testing.T) {
	for _, tc := range []struct {
		name, phase, request string
		available, fails     bool
		want                 int
	}{
		{"draft", "draft", "", true, false, 409},
		{"discarded", "discarded", "", true, false, 409},
		{"invalid request", "starting", "{", true, false, 409},
		{"missing platform", "starting", "{}", true, false, 409},
		{"unavailable", "starting", `{"platform":"opencode"}`, false, false, 503},
		{"write failure", "starting", `{"platform":"opencode"}`, true, true, 500},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := statetest.Open(t, Schema)
			if _, err := db.SQL().Exec(`INSERT INTO conversation_draft(id,metadata,phase,request,created_at) VALUES(?,'{}',?,?,1)`, draftID, tc.phase, tc.request); err != nil {
				t.Fatal(err)
			}
			d := Deps{DB: db.SQL()}
			if tc.available {
				d.Archive = func(context.Context, string, string, int64, bool) error {
					if tc.fails {
						return errors.New("disk full")
					}
					t.Fatal("unexpected archive")
					return nil
				}
			}
			w := httptest.NewRecorder()
			moduletest.Mount(NewModule(d)).ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/session-drafts/"+draftID+"/archive", nil))
			if w.Code != tc.want {
				t.Fatal(w.Code, w.Body.String())
			}
		})
	}
}

func TestDraftArchivePersistenceAndMissingIdentity(t *testing.T) {
	for _, missingDB := range []bool{false, true} {
		d := Deps{}
		want := http.StatusServiceUnavailable
		if !missingDB {
			d.DB = statetest.Open(t, Schema).SQL()
			want = http.StatusNotFound
		}
		w := httptest.NewRecorder()
		moduletest.Mount(NewModule(d)).ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/session-drafts/"+draftID+"/archive", nil))
		if w.Code != want {
			t.Fatal(w.Code, w.Body.String())
		}
	}
}

func TestArchiveFailedDraftWithoutStoredHistory(t *testing.T) {
	for _, tc := range []struct {
		name         string
		phase        string
		watermarkErr error
		wantCode     int
		wantArchived bool
		wantMark     int64
	}{
		{"failed history unavailable", "failed", platforms.ErrHistoryUnavailable, http.StatusNoContent, true, 1},
		{"failed not found", "failed", platforms.ErrNotFound, http.StatusNoContent, true, 1},
		{"failed creating", "failed", sessioncatalog.ErrCreating, http.StatusNoContent, true, 1},
		{"interrupted history unavailable", "interrupted", platforms.ErrHistoryUnavailable, http.StatusNoContent, true, 1},
		{"failed remote unreachable", "failed", platforms.ErrPlatformUnreachable, http.StatusInternalServerError, false, 0},
		{"ready history unavailable", "ready", platforms.ErrHistoryUnavailable, http.StatusInternalServerError, false, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := statetest.Open(t, Schema)
			if _, err := db.SQL().Exec(`INSERT INTO conversation_draft(id,metadata,phase,request,result,error,error_version,created_at) VALUES(?,'{}',?,?,?,'unsupported',1,1)`,
				draftID, tc.phase, `{"platform":"antigravity"}`, `{"sessionId":"`+draftID+`"}`); err != nil {
				t.Fatal(err)
			}
			var gotMark int64
			d := Deps{
				DB: db.SQL(),
				ArchiveWatermark: func(context.Context, string, string) (int64, error) {
					return 0, tc.watermarkErr
				},
				Archive: func(ctx context.Context, platform, id string, updated int64, archived bool) error {
					gotMark = updated
					return db.ArchiveSession(ctx, platform, id, updated)
				},
			}
			w := httptest.NewRecorder()
			moduletest.Mount(NewModule(d)).ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/session-drafts/"+draftID+"/archive", nil))
			if w.Code != tc.wantCode {
				t.Fatalf("status = %d, want %d (%s)", w.Code, tc.wantCode, w.Body.String())
			}
			if gotMark != tc.wantMark {
				t.Fatalf("watermark = %d, want %d", gotMark, tc.wantMark)
			}
			row, err := (draftStore{db.SQL()}).get(t.Context(), draftID)
			if err != nil {
				t.Fatal(err)
			}
			if row.Archived != tc.wantArchived || row.ErrorAcknowledged != tc.wantArchived {
				t.Fatalf("row archived=%t acknowledged=%t, want %t", row.Archived, row.ErrorAcknowledged, tc.wantArchived)
			}
		})
	}
}
