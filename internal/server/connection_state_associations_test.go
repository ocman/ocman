package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/httpx"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/state"
)

func TestConnectionFlagNormalizationPreservesRoutedRoutineAssociation(t *testing.T) {
	s, reg := newSessionsTestServer(t)
	p := eventConnection(t, reg, "cnx_work", "local", "source")
	id := eventCatalogueRow(t, s, "local", "source")
	if err := s.stateDB.CreateRoutine(t.Context(), state.Routine{ID: "rt", Name: "Review", Prompt: "review", Directory: "/repo", RemoteID: "local", SessionMode: "new", ScheduleKind: "none", ScheduleConfigJSON: "{}", CreatedAt: 1, UpdatedAt: 1}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.stateDB.ClaimRoutineRun(t.Context(), state.RoutineRun{ID: "run", RoutineID: "rt", Trigger: "manual", State: "running", OccurrenceAt: 1, CreatedAt: 1}); err != nil {
		t.Fatal(err)
	}
	if err := s.stateDB.LinkRoutineRun(t.Context(), "run", "cnx_work", id, 2, false); err != nil {
		t.Fatal(err)
	}
	if err := s.stateDB.PinSession(t.Context(), "claudecode", id); err != nil {
		t.Fatal(err)
	}
	rows := []db.Session{{ID: id, Platform: "cnx_work", Status: db.StatusDone}}
	if err := s.applySessionStateReadOnly(t.Context(), rows); err != nil {
		t.Fatal(err)
	}
	if rows[0].RoutineID != "rt" || !rows[0].Pinned {
		t.Fatalf("flag identity erased routed workflow association: %+v", rows[0])
	}
	p.SessionFn = func(id string) (*platforms.SessionDetail, error) {
		return &platforms.SessionDetail{Session: &db.Session{ID: id, Platform: "claudecode", Directory: "/repo", Status: db.StatusDone}}, nil
	}
	r := httptest.NewRequest(http.MethodGet, "/api/session/"+id+"?platform=cnx_work&peek=1", nil)
	r.SetPathValue("id", id)
	w := httptest.NewRecorder()
	s.handleSession(w, r)
	var detail platforms.SessionDetail
	if err := json.Unmarshal(w.Body.Bytes(), &detail); err != nil || w.Code != http.StatusOK || detail.Session == nil || detail.Session.RoutineID != "rt" {
		t.Fatalf("detail lost routed association: %d %s %v", w.Code, w.Body.String(), err)
	}
}

// The bounded overlay probe set must carry parent identities under the
// folded native platform too: a child routed through a connection is tagged
// by a run linked under the owner's native key.
func TestConnectionOverlayProbesFoldedParentAssociation(t *testing.T) {
	s, reg := newSessionsTestServer(t)
	eventConnection(t, reg, "cnx_work", "local", "source")
	if err := s.stateDB.CreateRoutine(t.Context(), state.Routine{ID: "rt", Name: "Review", Prompt: "review", Directory: "/repo", RemoteID: "local", SessionMode: "new", ScheduleKind: "none", ScheduleConfigJSON: "{}", CreatedAt: 1, UpdatedAt: 1}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.stateDB.ClaimRoutineRun(t.Context(), state.RoutineRun{ID: "run", RoutineID: "rt", Trigger: "manual", State: "running", OccurrenceAt: 1, CreatedAt: 1}); err != nil {
		t.Fatal(err)
	}
	if err := s.stateDB.LinkRoutineRun(t.Context(), "run", "claudecode", "ses-parent", 2, false); err != nil {
		t.Fatal(err)
	}
	rows := []db.Session{{ID: "ses-child", Platform: "cnx_work", ParentID: "ses-parent", Status: db.StatusDone}}
	if err := s.applySessionStateReadOnly(t.Context(), rows); err != nil {
		t.Fatal(err)
	}
	if rows[0].RoutineID != "rt" {
		t.Fatalf("bounded overlay missed the folded-platform parent tag: %+v", rows[0])
	}
}

func TestConnectionWorkflowTagsRetainMigratedAndExplicitAssociations(t *testing.T) {
	s, reg := newSessionsTestServer(t)
	eventConnection(t, reg, "cnx_work", "local", "source")
	tags := map[state.Key]string{{Platform: "claudecode", SessionID: "migrated"}: "old-run", {Platform: "claudecode", SessionID: "explicit"}: "old-run", {Platform: "cnx_work", SessionID: "explicit"}: "named-run"}
	for id, want := range map[string]string{"migrated": "old-run", "explicit": "named-run", "missing": ""} {
		if got := s.sessionAssociationID(tags, "cnx_work", id); got != want {
			t.Fatalf("%s: got %s want %s", id, got, want)
		}
	}
}

func TestSessionHistoryErrorsIdentifyPlatformAndSession(t *testing.T) {
	s, reg := newSessionsTestServer(t)
	p := eventConnection(t, reg, "cnx_work", "local", "source")
	p.Name = "Claude Code"
	const id = "test-session"

	for _, tc := range []struct {
		code string
		err  error
	}{
		{httpx.HistorySyncingCode, platforms.ErrHistorySyncing},
		{"history-unavailable", platforms.ErrHistoryUnavailable},
	} {
		t.Run(tc.code, func(t *testing.T) {
			p.SessionFn = func(string) (*platforms.SessionDetail, error) { return nil, tc.err }
			for _, route := range []struct {
				path   string
				handle http.HandlerFunc
			}{
				{"/api/session/" + id + "?platform=cnx_work&peek=1", s.handleSession},
				{"/api/session/root/tasks?platform=cnx_work&ids=" + id, s.handleSessionTasks},
			} {
				r := httptest.NewRequest(http.MethodGet, route.path, nil)
				r.SetPathValue("id", id)
				w := httptest.NewRecorder()
				route.handle(w, r)
				want := tc.err.Error() + ` (platform "Claude Code", platform ID "cnx_work", session ID "` + id + `")`
				if w.Code != http.StatusServiceUnavailable || w.Header().Get(httpx.ConversationErrorHeader) != tc.code || strings.TrimSpace(w.Body.String()) != want {
					t.Errorf("%s: got %d %v %q, want 503 with %q and %q", route.path, w.Code, w.Header(), w.Body.String(), tc.code, want)
				}
			}
		})
	}
}
