package sessionlifecycle

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"

	mcplib "github.com/mark3labs/mcp-go/mcp"
	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/hostsvc"
	internalmcp "github.com/ocman/ocman/internal/mcp"
	"github.com/ocman/ocman/internal/module/moduletest"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/sessioncatalog"
	"github.com/ocman/ocman/internal/state"
	"github.com/ocman/ocman/internal/state/statetest"
)

const investigationParentID = "ocm_492cde6e-4332-487c-883d-51bba224dba8"

var investigationParent = DraftParent{Platform: "opencode", SessionID: investigationParentID}

func resolveTestInvestigationParent(_ context.Context, id, _ string, _ *internalmcp.SessionCaller) (DraftParent, error) {
	if id != investigationParentID {
		return DraftParent{}, errors.New("unknown parent")
	}
	return investigationParent, nil
}

type investigationSessions struct{ Sessions }

func (investigationSessions) KnownPlatform(id string) bool { return id == "r-builder:claudecode" }

func callInvestigationTool(t *testing.T, m *Module, args map[string]any) *mcplib.CallToolResult {
	t.Helper()
	tools := m.Tools()
	if len(tools) != 1 || tools[0].Tool.Name != "investigate_link" {
		t.Fatalf("unexpected tools: %v", tools)
	}
	var req mcplib.CallToolRequest
	req.Params.Arguments = args
	result, err := tools[0].Handler(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func TestInvestigationLinkOpensUnsentDraft(t *testing.T) {
	const project = "/projects/build & test #(app)"
	const problem = "/check is unexpectedly slow\nOnly on a cold build."
	for _, tc := range []struct{ name, remoteID, owner string }{
		{"unique local project", "", "local"},
		{"explicit local machine", "local", "local"},
		{"explicit remote machine", "builder", "builder"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := statetest.Open(t, Schema)
			router := hostsvc.NewRouter(nil)
			router.RegisterRemote("builder", nil)
			var sent int
			var creatorWriteErr error
			m := NewModule(Deps{DB: store.SQL(), Router: func() *hostsvc.Router { return router },
				Sessions: func() Sessions { return investigationSessions{} },
				CreatePlatform: func(_ context.Context, _ hostsvc.Host, requested, model string) (string, string, error) {
					id, err := platforms.PlatformForModel(requested, model)
					return id, string(platforms.ID(id).Base()), err
				},
				InvestigationParent: resolveTestInvestigationParent,
				RecordDraftCreator: func(ctx context.Context, platform, id string, parent DraftParent) error {
					if creatorWriteErr != nil {
						return creatorWriteErr
					}
					return store.RecordSessionCreator(ctx, state.SessionCreator{SessionID: id, Platform: platform, CreatorSessionID: parent.SessionID, CreatorPlatform: parent.Platform})
				},
				SendNow: func(ctx context.Context, platform string, request platforms.SendMessageRequest) error {
					sent++
					creator, err := store.GetSessionCreator(ctx, platform, request.SessionID)
					if err != nil || creator == nil || creator.CreatorSessionID != investigationParentID || creator.CreatorPlatform != investigationParent.Platform {
						t.Fatalf("expected lineage before sending, got %+v (%v)", creator, err)
					}
					return nil
				},
				Projects: func(context.Context) ([]db.ProjectStats, error) {
					projects := []db.ProjectStats{{Directory: project}}
					if tc.remoteID != "" {
						projects = append(projects, db.ProjectStats{Directory: project, RemoteID: "builder"})
					}
					return projects, nil
				}})
			args := map[string]any{"project": project, "problem": problem, "parent_session_id": investigationParentID}
			var wantPlatform, wantModel string
			if tc.remoteID != "" {
				args["remote_id"] = tc.remoteID
			}
			if tc.owner == "builder" {
				wantPlatform, wantModel = "r-builder:claudecode", "claudecode:anthropic/sonnet"
				args["platform"], args["model"] = wantPlatform, "anthropic/sonnet"
				delete(args, "remote_id") // The compound platform selects the machine.
			}
			result := callInvestigationTool(t, m, args)
			if result.IsError {
				t.Fatal(result.Content)
			}
			var link struct{ URL, Markdown string }
			text := result.Content[0].(mcplib.TextContent).Text
			if err := json.Unmarshal([]byte(text), &link); err != nil {
				t.Fatal(err)
			}
			u, err := url.Parse(link.URL)
			if err != nil {
				t.Fatal(err)
			}
			id := u.Query().Get("draftId")
			if !sessioncatalog.IsID(id) || u.IsAbs() || u.Host != "" || u.Fragment != "" || u.Path != "/session/"+id || u.Query().Get("dir") != project || strings.Contains(link.URL, "slow") || link.Markdown != "[Investigate this]("+link.URL+")" {
				t.Fatalf("invalid draft link: %+v", link)
			}
			if remote := u.Query().Get("remoteId"); (tc.owner == "local" && remote != "") || (tc.owner != "local" && remote != tc.owner) {
				t.Fatalf("link points to machine %q, want %q", remote, tc.owner)
			}
			w := moduletest.Do(moduletest.Mount(m), http.MethodGet, "/api/session-drafts/"+id, "", "")
			var draft struct {
				ID, Phase string
				Request   json.RawMessage
				Metadata  struct{ Text, Directory, RemoteID, Platform, Model string }
				Revision  string
			}
			if err := json.Unmarshal(w.Body.Bytes(), &draft); err != nil || w.Code != http.StatusOK {
				t.Fatalf("draft read: %d %s (%v)", w.Code, w.Body, err)
			}
			if draft.ID != id || draft.Phase != "draft" || len(draft.Request) != 0 || draft.Metadata.Directory != project || draft.Metadata.RemoteID != tc.owner || !strings.HasPrefix(draft.Metadata.Text, "Investigate this problem") || !strings.HasSuffix(draft.Metadata.Text, problem) {
				t.Fatalf("want an unsent investigation draft: %+v", draft)
			}
			if draft.Metadata.Platform != wantPlatform || u.Query().Get("platform") != wantPlatform || draft.Metadata.Model != wantModel {
				t.Fatalf("unexpected presets for link %s: %+v", u, draft.Metadata)
			}
			if sent != 0 {
				t.Fatal("an agent already received the prompt")
			}
			// An editor writes only browser-owned metadata; it cannot change the parent.
			edit, err := json.Marshal(map[string]string{"directory": project, "remoteId": tc.owner, "text": "Edited investigation", "parent_session_id": "spoof"})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := (draftStore{store.SQL()}).saveVersion(t.Context(), id, edit, draft.Revision, false); err != nil {
				t.Fatal(err)
			}
			first := startRequest{DraftID: id, Send: &startSendBody{Message: "Edited investigation"}}
			creatorWriteErr = errors.New("test write failure")
			if err := m.deliverFirst(t.Context(), first, "actual-platform", id); err == nil || sent != 0 {
				t.Fatalf("failed lineage write should block delivery, got %d sends (%v)", sent, err)
			}
			creatorWriteErr = nil
			if err := m.deliverFirst(t.Context(), first, "actual-platform", id); err != nil || sent != 1 {
				t.Fatalf("expected prompt delivery, got %d sends (%v)", sent, err)
			}
			if next := callInvestigationTool(t, m, args); next.IsError || strings.Contains(next.Content[0].(mcplib.TextContent).Text, id) {
				t.Fatalf("second link should identify a fresh draft: %+v", next)
			}
		})
	}
}

func TestInvestigationLinkRejectsInvalidRequestsWithoutSaving(t *testing.T) {
	store := statetest.Open(t, Schema)
	router := hostsvc.NewRouter(nil)
	var listErr error
	m := NewModule(Deps{DB: store.SQL(), Router: func() *hostsvc.Router { return router },
		InvestigationParent: resolveTestInvestigationParent,
		RecordDraftCreator:  func(context.Context, string, string, DraftParent) error { return nil },
		Projects: func(context.Context) ([]db.ProjectStats, error) {
			return []db.ProjectStats{{Directory: "/repo"}, {Directory: "/repo", RemoteID: "offline"}}, listErr
		}})
	for _, tc := range []struct {
		name, want string
		args       map[string]any
	}{
		{"missing problem", "non-empty text", map[string]any{"project": "/repo"}},
		{"blank problem", "non-empty text", map[string]any{"project": "/repo", "problem": " \n"}},
		{"oversized problem", "64 KiB", map[string]any{"project": "/repo", "problem": strings.Repeat("x", 65537)}},
		{"relative project", "absolute project directory", map[string]any{"project": "repo", "problem": "Slow build"}},
		{"unknown project", "project not found", map[string]any{"project": "/unknown", "problem": "Slow build"}},
		{"invalid machine", "remote_id must be a string", map[string]any{"project": "/repo", "problem": "Slow build", "remote_id": true}},
		{"malformed model", "model must be provider/model", map[string]any{"project": "/repo", "problem": "Slow build", "model": "sonnet"}},
		{"conflicting owner", "does not belong to remote_id", map[string]any{"project": "/repo", "problem": "Slow build", "platform": "r-builder:claudecode", "remote_id": "local"}},
		{"missing parent", "parent_session_id is required", map[string]any{"project": "/repo", "problem": "Slow build"}},
		{"unknown parent", "could not be resolved", map[string]any{"project": "/repo", "problem": "Slow build", "remote_id": "local", "parent_session_id": "unknown"}},
		{"ambiguous machine", "multiple machines", map[string]any{"project": "/repo", "problem": "Slow build"}},
		{"disconnected machine", "not connected", map[string]any{"project": "/repo", "problem": "Slow build", "remote_id": "offline"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.name != "missing parent" && tc.args["parent_session_id"] == nil {
				tc.args["parent_session_id"] = investigationParentID
			}
			result := callInvestigationTool(t, m, tc.args)
			if !result.IsError || !strings.Contains(result.Content[0].(mcplib.TextContent).Text, tc.want) {
				t.Fatalf("expected %q, got %+v", tc.want, result)
			}
		})
	}
	args := map[string]any{"project": "/repo", "problem": "Slow build", "remote_id": "local", "parent_session_id": investigationParentID}
	listErr = errors.New("test project listing failure")
	if result := callInvestigationTool(t, m, args); !result.IsError || !strings.Contains(result.Content[0].(mcplib.TextContent).Text, "could not load Ocman projects") {
		t.Fatalf("expected project listing error, got %+v", result)
	}
	listErr = nil
	if _, err := store.SQL().Exec(`CREATE TRIGGER reject_draft BEFORE INSERT ON conversation_draft BEGIN SELECT RAISE(ABORT, 'test write failure'); END`); err != nil {
		t.Fatal(err)
	}
	if result := callInvestigationTool(t, m, args); !result.IsError || !strings.Contains(result.Content[0].(mcplib.TextContent).Text, "could not save the investigation draft") {
		t.Fatalf("expected save error, got %+v", result)
	}
	if w := moduletest.Do(moduletest.Mount(m), http.MethodGet, "/api/session-drafts", "", ""); w.Code != http.StatusOK || strings.TrimSpace(w.Body.String()) != "[]" {
		t.Fatalf("rejected requests must not save drafts: %d %s", w.Code, w.Body)
	}
}

func TestInvestigationToolRequiresDraftPersistenceAndProjects(t *testing.T) {
	if tools := NewModule(Deps{}).Tools(); len(tools) != 0 {
		t.Fatalf("tool advertised without persistence: %v", tools)
	}
	if tools := NewModule(Deps{DB: statetest.Open(t, Schema).SQL()}).Tools(); len(tools) != 0 {
		t.Fatalf("tool advertised without projects: %v", tools)
	}
}
