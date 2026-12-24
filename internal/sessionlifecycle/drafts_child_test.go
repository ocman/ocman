package sessionlifecycle

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/ocman/ocman/internal/hostsvc"
	internalmcp "github.com/ocman/ocman/internal/mcp"
	"github.com/ocman/ocman/internal/module/moduletest"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/state/statetest"
)

func childDraftBody(parent string) string {
	return `{"directory":"/repo","remoteId":"local","platform":"opencode","parentSessionId":"` + parent + `"}`
}

func TestChildDraftKeepsParentThroughEditsAndDelivery(t *testing.T) {
	store := statetest.Open(t, Schema)
	var linked []DraftParent
	m := NewModule(Deps{DB: store.SQL(), InvestigationParent: resolveTestInvestigationParent,
		Owner: func(http.ResponseWriter, string, string) (hostsvc.Host, bool) { return &startHost{}, true },
		RecordDraftCreator: func(_ context.Context, _, _ string, parent DraftParent) error {
			linked = append(linked, parent)
			return nil
		},
		SendNow: func(context.Context, string, platforms.SendMessageRequest) error {
			if len(linked) != 1 {
				t.Fatal("the parent must be linked before the first prompt is sent")
			}
			return nil
		}})
	mux := moduletest.Mount(m)
	w := moduletest.Do(mux, http.MethodPost, "/api/session-drafts", childDraftBody(investigationParentID), "")
	var draft ConversationDraft
	if err := json.Unmarshal(w.Body.Bytes(), &draft); err != nil || w.Code != http.StatusCreated {
		t.Fatalf("create: %d %s (%v)", w.Code, w.Body, err)
	}
	if draft.Phase != "draft" || draft.ParentSessionID != investigationParentID || !strings.Contains(string(draft.Metadata), `"/repo"`) {
		t.Fatalf("unexpected draft: %+v", draft)
	}
	// Switching machine or project rewrites metadata, never the parent.
	saved, err := (draftStore{store.SQL()}).saveVersion(t.Context(), draft.ID, json.RawMessage(`{"directory":"/other","remoteId":"box","parentSessionId":"spoof"}`), draft.Revision, false)
	if err != nil || saved.ParentSessionID != investigationParentID {
		t.Fatalf("saved = %+v (%v)", saved, err)
	}
	if err := m.deliverFirst(t.Context(), startRequest{DraftID: draft.ID, Send: &startSendBody{Message: "go"}}, "opencode", draft.ID); err != nil {
		t.Fatal(err)
	}
	if len(linked) != 1 || linked[0] != investigationParent {
		t.Fatalf("linked = %+v", linked)
	}
}

func TestChildDraftRejectsInvalidRequestsWithoutSaving(t *testing.T) {
	store := statetest.Open(t, Schema)
	record := func(context.Context, string, string, DraftParent) error { return nil }
	owner := func(w http.ResponseWriter, _, remoteID string) (hostsvc.Host, bool) {
		if remoteID == "gone" {
			http.Error(w, "remote gone is not connected", http.StatusServiceUnavailable)
			return nil, false
		}
		return &startHost{}, true
	}
	full := Deps{DB: store.SQL(), Owner: owner, InvestigationParent: resolveTestInvestigationParent, RecordDraftCreator: record}
	failing := func(err error) Deps {
		d := full
		d.InvestigationParent = func(context.Context, string, string, *internalmcp.SessionCaller) (DraftParent, error) {
			return DraftParent{}, fmt.Errorf("resolving parent: %w", err)
		}
		return d
	}
	for _, tc := range []struct {
		name, body string
		deps       Deps
		want       int
	}{
		{"no database", childDraftBody(investigationParentID), Deps{}, http.StatusServiceUnavailable},
		{"no lineage", childDraftBody(investigationParentID), Deps{DB: store.SQL()}, http.StatusServiceUnavailable},
		{"malformed body", `{`, full, http.StatusBadRequest},
		{"relative directory", `{"directory":"repo","parentSessionId":"` + investigationParentID + `"}`, full, http.StatusBadRequest},
		{"conflicting owner", `{"directory":"/repo","platform":"r-box:opencode","remoteId":"local","parentSessionId":"` + investigationParentID + `"}`, full, http.StatusBadRequest},
		{"missing parent", childDraftBody(""), full, http.StatusBadRequest},
		{"native parent", childDraftBody("ses_native"), full, http.StatusBadRequest},
		{"unknown parent", childDraftBody("ocm_00000000-0000-4000-8000-000000000000"), full, http.StatusNotFound},
		{"parent not found", childDraftBody(investigationParentID), failing(platforms.ErrNotFound), http.StatusNotFound},
		{"destination offline", `{"directory":"/repo","remoteId":"gone","parentSessionId":"` + investigationParentID + `"}`, full, http.StatusServiceUnavailable},
		{"owner unreachable", childDraftBody(investigationParentID), failing(platforms.ErrPlatformUnreachable), http.StatusServiceUnavailable},
		{"owner offline", childDraftBody(investigationParentID), failing(platforms.ErrRemoteOffline), http.StatusServiceUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if w := moduletest.Do(moduletest.Mount(NewModule(tc.deps)), http.MethodPost, "/api/session-drafts", tc.body, ""); w.Code != tc.want {
				t.Fatalf("status = %d %s, want %d", w.Code, w.Body, tc.want)
			}
		})
	}
	drafts, err := (draftStore{store.SQL()}).list(t.Context())
	if err != nil || len(drafts) != 0 {
		t.Fatalf("rejected requests saved drafts: %+v (%v)", drafts, err)
	}
	if _, err := store.SQL().Exec(`CREATE TRIGGER reject_draft BEFORE INSERT ON conversation_draft BEGIN SELECT RAISE(ABORT, 'test write failure'); END`); err != nil {
		t.Fatal(err)
	}
	if w := moduletest.Do(moduletest.Mount(NewModule(full)), http.MethodPost, "/api/session-drafts", childDraftBody(investigationParentID), ""); w.Code != http.StatusInternalServerError {
		t.Fatalf("write failure status = %d", w.Code)
	}
}
