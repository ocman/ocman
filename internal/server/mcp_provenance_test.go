package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/hostsvc"
	internalmcp "github.com/ocman/ocman/internal/mcp"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/platforms/owned"
	"github.com/ocman/ocman/internal/sessioncatalog"
	"github.com/ocman/ocman/internal/state"
	"github.com/ocman/ocman/internal/statev2"
	"github.com/ocman/ocman/internal/statev2/statev2test"
)

type provenanceNative struct{ *fakePlatform }

func (p *provenanceNative) LiveDirectoryCatalog(ctx context.Context, req platforms.DirectoryCatalogRequest) (*platforms.DirectoryCatalog, error) {
	return p.DirectoryCatalog(ctx, req)
}

func (*provenanceNative) HistoryIdentity(context.Context) (platforms.HistoryIdentity, error) {
	return platforms.HistoryIdentity{Platform: "opencode", SourceKey: "source"}, nil
}

func provenanceFixture(t *testing.T) (*Server, string, *mcpCreateHost, *statev2.DB) {
	t.Helper()
	s, reg := newSessionsTestServer(t)
	store, err := sessioncatalog.New(s.stateDB)
	if err != nil {
		t.Fatal(err)
	}
	source := sessioncatalog.Source{OwnerID: "owner", Platform: "opencode", SourceKey: "source"}
	if _, err := store.Reconcile(t.Context(), source, []sessioncatalog.NativeSession{{ID: "native-caller", Directory: "/source/project"}}); err != nil {
		t.Fatal(err)
	}
	row, err := store.FindBinding(t.Context(), sessioncatalog.Binding{OwnerID: "owner", Platform: "opencode", SourceKey: "source", NativeID: "native-caller"})
	if err != nil {
		t.Fatal(err)
	}
	native := &provenanceNative{&fakePlatform{PlatformID: "opencode", DirectoryCatalogFn: mcpTestCatalog("p/model"), SessionFn: func(string) (*platforms.SessionDetail, error) {
		t.Fatal("provenance must not load conversation history")
		return nil, platforms.ErrHistoryUnavailable
	}}}
	history := statev2test.Open(t)
	adapter, err := owned.New(t.Context(), native, store, history, "owner")
	if err != nil {
		t.Fatal(err)
	}
	if err := reg.RegisterConnection("cnx_caller", adapter); err != nil {
		t.Fatal(err)
	}
	reg.SetSourceResolver(func(_ context.Context, owner, kind, source string) (platforms.ID, error) {
		if owner == "owner" && kind == "opencode" && source == "source" {
			return "cnx_caller", nil
		}
		return "", platforms.ErrNotFound
	})
	s.sessions.WithSessionCatalogue(store, "owner")
	s.historyOwner = "owner"
	host := &mcpCreateHost{ensureHost: &ensureHost{ensure: func(context.Context, hostsvc.EnsureProjectOpencodeRequest) (*hostsvc.EnsureRuntimeResult, error) {
		return &hostsvc.EnsureRuntimeResult{}, nil
	}}}
	s.hostRouter = hostsvc.NewRouter(host)
	reg.Register(&fakePlatform{PlatformID: "claudecode", DirectoryCatalogFn: mcpTestCatalog("p/model"), SessionFn: func(id string) (*platforms.SessionDetail, error) {
		return &platforms.SessionDetail{Session: &db.Session{ID: id, Directory: "/another/project"}}, nil
	}, SendMessageFn: func(platforms.SendMessageRequest) error { return nil }})
	return s, row.ID, host, history
}

func TestMCPCreateSessionRemoteModelInheritance(t *testing.T) {
	const remotePlatform = "r-machine:opencode"
	const directory = "/remote/repo"
	for _, tc := range []struct {
		name, projectModel, want  string
		catalogError, unavailable bool
	}{
		{name: "absent model uses project default", projectModel: "p/project", want: "p/project"},
		{name: "unavailable model uses project default", projectModel: "p/project", want: "p/project", unavailable: true},
		{name: "catalog error leaves platform default", catalogError: true},
		{name: "available model despite ancillary catalog error", projectModel: "p/project", want: "p/caller-only"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, caller, _, history := provenanceFixture(t)
			if err := history.RegisterInstance(t.Context(), statev2.Instance{ID: "source", OwnerID: "owner", Platform: "opencode", SourceKey: "source"}); err != nil {
				t.Fatal(err)
			}
			if _, err := history.Commit(t.Context(), statev2.Batch{
				Session:  statev2.Session{Key: statev2.Key{InstanceID: "source", SessionID: caller}, Directory: "/source/project", ReadFormat: statev2.ConversationReadFormat},
				Messages: []statev2.Message{{ID: "assistant", Role: "assistant", ConversationVisible: true, Extensions: json.RawMessage(`{"role":"assistant","providerID":"p","modelID":"caller-only"}`)}},
			}); err != nil {
				t.Fatal(err)
			}
			if tc.projectModel != "" {
				if err := s.stateDB.SetProjectSettings(t.Context(), directory, state.ProjectSettings{Models: []string{tc.projectModel}}); err != nil {
					t.Fatal(err)
				}
			}
			owner := &ensureHost{owner: "machine", ensure: func(context.Context, hostsvc.EnsureProjectOpencodeRequest) (*hostsvc.EnsureRuntimeResult, error) {
				return &hostsvc.EnsureRuntimeResult{}, nil
			}}
			s.hostRouter.RegisterRemote("machine", owner)
			var sent platforms.SendMessageRequest
			var allocationModel string
			s.registry.Register(&fakePlatform{PlatformID: remotePlatform,
				DirectoryCatalogFn: func(req platforms.DirectoryCatalogRequest) (*platforms.DirectoryCatalog, error) {
					if req.Directory != directory {
						t.Fatalf("catalog directory = %q, want %q", req.Directory, directory)
					}
					if tc.catalogError {
						return nil, errors.New("catalog unavailable")
					}
					if tc.want == "p/caller-only" {
						if !req.ModelsOnly {
							return nil, errors.New("command listing unavailable")
						}
						return mcpTestCatalog("p/project", "p/caller-only")(req)
					}
					catalog, _ := mcpTestCatalog("p/project")(req)
					if tc.unavailable {
						catalog.Models.Models = append(catalog.Models.Models, platforms.SessionModel{Provider: "p", Model: "caller-only"})
					}
					return catalog, nil
				},
				CreateSessionFn: func(req platforms.CreateSessionRequest) (*platforms.CreateSessionResponse, error) {
					allocationModel = req.Creation.Model
					return &platforms.CreateSessionResponse{ID: "child"}, nil
				},
				SendMessageFn: func(req platforms.SendMessageRequest) error { sent = req; return nil },
			})
			w := callProvenanceCreate(t, s, map[string]any{"ai.opencode/sessionID": "native-caller"}, map[string]any{
				"action": "create", "prompt": "fix it", "directory": directory, "platform": remotePlatform, "worktree": false,
			})
			if strings.Contains(w.Body.String(), `"isError":true`) || sent.SessionID != "child" || !sent.FirstPrompt || sent.Model != tc.want {
				t.Fatalf("remote first prompt = %#v, want model %q; response %s", sent, tc.want, w.Body.String())
			}
			if allocationModel != tc.want {
				t.Fatalf("remote creation model = %q, want %q", allocationModel, tc.want)
			}
		})
	}
}

func callProvenanceCreate(t *testing.T, s *Server, meta map[string]any, args map[string]any, headers ...map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	body, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": "sessions", "arguments": args, "_meta": meta}})
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(string(body)))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Accept", "application/json, text/event-stream")
	for _, values := range headers {
		for k, v := range values {
			r.Header.Set(k, v)
		}
	}
	w := httptest.NewRecorder()
	internalmcp.New(internalmcp.Deps{SessionService: sessionMCPService{s}, SessionOwnerID: s.historyOwner}).Handler().ServeHTTP(w, r)
	return w
}

type investigationMCPHost struct{ *mcpCreateHost }

func (investigationMCPHost) Projects(context.Context) ([]db.ProjectStats, error) {
	return []db.ProjectStats{{Directory: "/another/project"}}, nil
}

func TestMCPInvestigationLinkValidatesParent(t *testing.T) {
	s, parent, host, _ := provenanceFixture(t)
	s.hostRouter = hostsvc.NewRouter(investigationMCPHost{host})
	mux := mustRoutes(t, s)
	for _, tc := range []struct {
		name, id, caller string
		invalid          bool
	}{
		{"canonical parent", parent, "", false},
		{"native parent with context", "native-caller", "native-caller", false},
		{"native parent without context", "native-caller", "", true},
		{"conflicting parent", "other-native", "native-caller", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			params := map[string]any{"name": "investigate_link", "arguments": map[string]any{
				"parent_session_id": tc.id, "project": "/another/project", "problem": "Build is slow",
			}}
			if tc.caller != "" {
				params["_meta"] = map[string]string{"ai.opencode/sessionID": tc.caller}
			}
			body, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": params})
			if err != nil {
				t.Fatal(err)
			}
			r := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(string(body)))
			r.RemoteAddr = "127.0.0.1:1"
			r.Header.Set("Content-Type", "application/json")
			r.Header.Set("Accept", "application/json, text/event-stream")
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, r)
			text := w.Body.String()
			if w.Code != http.StatusOK || strings.Contains(text, `"isError":true`) != tc.invalid || strings.Contains(text, "?openDraft=1") == tc.invalid {
				t.Fatalf("investigate_link = %d %s", w.Code, text)
			}
		})
	}
}

func TestMCPCreateRejectsUnresolvedHiddenCallerBeforeLaunch(t *testing.T) {
	for _, scenario := range []string{"unknown", "malformed", "conflicting argument", "disconnected", "storage failure"} {
		t.Run(scenario, func(t *testing.T) {
			s, _, host, _ := provenanceFixture(t)
			args := map[string]any{"action": "create", "prompt": "fix", "directory": "/another/project", "platform": "claudecode", "model": "p/model", "worktree": true}
			meta := map[string]any{"ai.opencode/sessionID": "native-caller"}
			switch scenario {
			case "unknown":
				meta["ai.opencode/sessionID"] = "unknown"
			case "malformed":
				meta["ai.opencode/sessionID"] = 42
			case "conflicting argument":
				args["session_id"] = "unrelated"
			case "disconnected":
				s.registry.Unregister("cnx_caller")
			case "storage failure":
				if _, err := s.stateDB.SQL().Exec(`DROP TABLE session_catalog`); err != nil {
					t.Fatal(err)
				}
			}
			w := callProvenanceCreate(t, s, meta, args)
			if !strings.Contains(w.Body.String(), `"isError":true`) || host.request.ProjectDir != "" {
				t.Fatalf("lost caller silently launched a child: %s; %+v", w.Body.String(), host.request)
			}
		})
	}
}

type cancellingProvenanceHost struct {
	*mcpCreateHost
	cancel context.CancelFunc
}

func (h *cancellingProvenanceHost) CreateWorktreeSession(ctx context.Context, req hostsvc.WorktreeSessionRequest) (*hostsvc.WorktreeSessionResult, error) {
	res, err := h.mcpCreateHost.CreateWorktreeSession(ctx, req)
	h.cancel()
	return res, err
}

func TestMCPCreateCancellationAfterAllocationKeepsProvenance(t *testing.T) {
	s, parent, host, _ := provenanceFixture(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	s.hostRouter = hostsvc.NewRouter(&cancellingProvenanceHost{host, cancel})
	worktree := true
	created, err := (sessionMCPService{s}).CreateSession(ctx, internalmcp.CreateSessionRequest{
		Platform: "claudecode", Model: "p/model", Directory: "/another/project", Prompt: "fix", Worktree: &worktree,
		Caller: &internalmcp.SessionCaller{Kind: "opencode", SessionID: "native-caller"},
	})
	if created.SessionID != "ses-new" || err == nil {
		t.Fatalf("cancelled launch = %+v, %v", created, err)
	}
	link, err := s.stateDB.GetSessionCreator(t.Context(), "claudecode", created.SessionID)
	if err != nil || link == nil || link.CreatorSessionID != parent {
		t.Fatalf("cancellation lost allocated child's provenance: %+v, %v", link, err)
	}
}

func TestMCPHiddenCallerKeepsAccountWithExplicitModel(t *testing.T) {
	s, parent, _, _ := provenanceFixture(t)
	w := callProvenanceCreate(t, s, map[string]any{"ai.opencode/sessionID": "native-caller"}, map[string]any{
		"action": "create", "prompt": "fix", "model": "p/model", "worktree": true,
	})
	link, err := s.stateDB.GetSessionCreator(t.Context(), "cnx_caller", "ses-new")
	if err != nil || link == nil || link.CreatorSessionID != parent {
		t.Fatalf("explicit model replaced caller's account: %+v, %v; %s", link, err, w.Body.String())
	}
}

type provenanceTarget struct{ *fakePlatform }

func (p *provenanceTarget) LiveDirectoryCatalog(ctx context.Context, req platforms.DirectoryCatalogRequest) (*platforms.DirectoryCatalog, error) {
	return p.DirectoryCatalog(ctx, req)
}

func (*provenanceTarget) HistoryIdentity(context.Context) (platforms.HistoryIdentity, error) {
	return platforms.HistoryIdentity{Platform: "claudecode", SourceKey: "target-source"}, nil
}

type provenanceIdentityHost struct {
	*mcpCreateHost
	id string
}

func (h *provenanceIdentityHost) CreateWorktreeSession(ctx context.Context, req hostsvc.WorktreeSessionRequest) (*hostsvc.WorktreeSessionResult, error) {
	res, err := h.mcpCreateHost.CreateWorktreeSession(ctx, req)
	res.SessionID = h.id
	return res, err
}

func TestMCPCreateRecordsResolvedDestinationAccount(t *testing.T) {
	s, parent, host, _ := provenanceFixture(t)
	store, err := sessioncatalog.New(s.stateDB)
	if err != nil {
		t.Fatal(err)
	}
	source := sessioncatalog.Source{OwnerID: "owner", Platform: "claudecode", SourceKey: "target-source"}
	if _, err := store.Reconcile(t.Context(), source, []sessioncatalog.NativeSession{{ID: "native-child", Directory: "/target"}}); err != nil {
		t.Fatal(err)
	}
	child, err := store.FindBinding(t.Context(), sessioncatalog.Binding{OwnerID: "owner", Platform: "claudecode", SourceKey: "target-source", NativeID: "native-child"})
	if err != nil {
		t.Fatal(err)
	}
	adapter, err := owned.New(t.Context(), &provenanceTarget{&fakePlatform{
		PlatformID: "claudecode", DirectoryCatalogFn: mcpTestCatalog("p/model"),
		SendMessageFn: func(req platforms.SendMessageRequest) error {
			if req.SessionID != "native-child" {
				t.Fatalf("sent to wrong session: %s", req.SessionID)
			}
			return nil
		},
	}}, store, statev2test.Open(t), "owner")
	if err != nil {
		t.Fatal(err)
	}
	s.registry.Register(adapter) // Legacy kind selects this target account.
	if err := s.registry.RegisterConnection("cnx_target", adapter); err != nil {
		t.Fatal(err)
	}
	s.registry.SetSourceResolver(func(_ context.Context, owner, kind, source string) (platforms.ID, error) {
		if owner == "owner" && kind == "opencode" && source == "source" {
			return "cnx_caller", nil
		}
		if owner == "owner" && kind == "claudecode" && source == "target-source" {
			return "cnx_target", nil
		}
		return "", platforms.ErrNotFound
	})
	s.hostRouter = hostsvc.NewRouter(&provenanceIdentityHost{host, child.ID})
	args := map[string]any{"action": "create", "prompt": "fix", "directory": "/target", "platform": "claudecode", "model": "p/model", "worktree": true}
	callerFree := callProvenanceCreate(t, s, nil, args)
	if strings.Contains(callerFree.Body.String(), `"isError":true`) || !strings.Contains(callerFree.Body.String(), "/session/"+child.ID+"?ownerPlatform=r-owner%3Acnx_target") {
		t.Fatalf("caller-free creation link lost the committed connection: %s", callerFree.Body.String())
	}
	w := callProvenanceCreate(t, s, map[string]any{"ai.opencode/sessionID": "native-caller"}, map[string]any{
		"action": "create", "prompt": "fix", "directory": "/target", "platform": "claudecode", "model": "p/model", "worktree": true,
	})
	link, err := s.stateDB.GetSessionCreator(t.Context(), "cnx_target", child.ID)
	if err != nil || link == nil || link.CreatorSessionID != parent {
		t.Fatalf("creator stored under destination alias instead of account: %+v, %v; %s", link, err, w.Body.String())
	}
}
