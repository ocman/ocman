package server

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/git"
	"github.com/ocman/ocman/internal/hostsvc"
	internalmcp "github.com/ocman/ocman/internal/mcp"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/state"
)

type mcpCreateHost struct {
	*ensureHost
	capable     bool
	base        string
	trees       []git.Worktree
	treesErr    error
	baseErr     error
	worktreeErr error
	request     hostsvc.WorktreeSessionRequest
}

func (h *mcpCreateHost) Capabilities() hostsvc.HostCaps {
	return hostsvc.HostCaps{SessionLaunch: h.capable}
}
func (h *mcpCreateHost) ListWorktrees(context.Context, string) ([]git.Worktree, error) {
	return h.trees, h.treesErr
}
func (h *mcpCreateHost) WorktreeDefaultBaseRef(context.Context, string) (string, error) {
	return h.base, h.baseErr
}
func (h *mcpCreateHost) CreateWorktreeSession(_ context.Context, req hostsvc.WorktreeSessionRequest) (*hostsvc.WorktreeSessionResult, error) {
	h.request = req
	return &hostsvc.WorktreeSessionResult{SessionID: "ses-new", WorktreePath: "/src/.worktrees/ocman/new"}, h.worktreeErr
}

func TestMCPCreateSession(t *testing.T) {
	srv := testServer(t)
	var ensured string
	host := &mcpCreateHost{ensureHost: &ensureHost{ensure: func(_ context.Context, req hostsvc.EnsureProjectOpencodeRequest) (*hostsvc.EnsureRuntimeResult, error) {
		ensured = req.ProjectDir
		return &hostsvc.EnsureRuntimeResult{Endpoint: "http://127.0.0.1:6620", RepoRoot: req.ProjectDir}, nil
	}}}
	srv.hostRouter = hostsvc.NewRouter(host)
	var created platforms.CreateSessionRequest
	var sent platforms.SendMessageRequest
	callerModel := ""
	sendErr := error(nil)
	reg := platforms.NewRegistry()
	reg.Register(&fakePlatform{PlatformID: "opencode", DirectoryCatalogFn: mcpTestCatalog("p/override", "p/m", "p/explicit", "p/current"),
		SessionFn: func(id string) (*platforms.SessionDetail, error) {
			if id != "ses-caller" {
				return nil, platforms.ErrNotFound
			}
			return &platforms.SessionDetail{Session: &db.Session{ID: id, Directory: "/src/.worktrees/ocman/feat-x"}, Messages: []db.Message{{Data: []byte(`{"role":"assistant","providerID":"p","modelID":"` + callerModel + `"}`)}}}, nil
		},
		CreateSessionFn: func(req platforms.CreateSessionRequest) (*platforms.CreateSessionResponse, error) {
			created = req
			return &platforms.CreateSessionResponse{ID: "ses-new"}, nil
		},
		SendMessageFn: func(req platforms.SendMessageRequest) error { sent = req; return sendErr },
	})
	srv.registry = reg
	svc := sessionMCPService{srv}
	if err := srv.stateDB.SetProjectSettings(t.Context(), "/src/ocman", state.ProjectSettings{Models: []string{"p/default"}}); err != nil {
		t.Fatal(err)
	}
	if err := srv.stateDB.SetSetting(t.Context(), defaultAgentKey, "custom"); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CreateSession(t.Context(), internalmcp.CreateSessionRequest{Prompt: "defaults", Directory: "/src/ocman"}); err != nil {
		t.Fatal(err)
	}
	if sent.Model != "p/default" || sent.Agent != "custom" {
		t.Fatalf("defaults = %#v", sent)
	}
	host.capable, host.base = true, "main"
	gotDefault, err := svc.CreateSession(t.Context(), internalmcp.CreateSessionRequest{Prompt: "defaults", Directory: "/src/ocman"})
	if err != nil || gotDefault.Directory != "/src/.worktrees/ocman/new" || !host.request.AutoName || host.request.Prompt != "defaults" || sent.Model != "p/default" {
		t.Fatalf("worktree default = %#v, %v, request %#v, sent %#v", gotDefault, err, host.request, sent)
	}
	useWorktree := false
	gotOverride, err := svc.CreateSession(t.Context(), internalmcp.CreateSessionRequest{Prompt: "override", Directory: "/src/ocman", Worktree: &useWorktree, Model: "p/override", Agent: "plan"})
	if err != nil || gotOverride.Directory != "/src/ocman" || sent.Model != "p/override" || sent.Agent != "plan" {
		t.Fatalf("override = %#v, %v, sent %#v", gotOverride, err, sent)
	}
	useWorktree = true
	host.worktreeErr = errors.New("worktree failed")
	var staged *internalmcp.SessionCreateStageError
	if _, err := svc.CreateSession(t.Context(), internalmcp.CreateSessionRequest{Prompt: "go", Directory: "/src/ocman", Worktree: &useWorktree}); !errors.Is(err, host.worktreeErr) || !errors.As(err, &staged) || staged.Stage != "worktree setup" {
		t.Fatalf("worktree error = %v", err)
	}
	// A validation failure inside the owner's worktree launch (for example a
	// rejected platform connection) is the caller-visible reason, as it already
	// is for in-place creation; it must not collapse to an opaque failure.
	_, host.worktreeErr = srv.sessions.Create(t.Context(), "opencode", platforms.CreateSessionRequest{})
	if _, err := svc.CreateSession(t.Context(), internalmcp.CreateSessionRequest{Prompt: "go", Directory: "/src/ocman", Worktree: &useWorktree}); !errors.Is(err, internalmcp.ErrInvalidSessionCreate) || !strings.Contains(err.Error(), "directory is required") || !strings.Contains(err.Error(), "fails the same way") {
		t.Fatalf("worktree validation error = %v", err)
	}
	host.capable = false

	// No directory: the caller's worktree folds to its project root.
	got, err := svc.CreateSession(context.Background(), internalmcp.CreateSessionRequest{Prompt: "go", Model: "p/m", Agent: "plan", Platform: "opencode", SessionID: "ses-caller"})
	if err != nil || got != (internalmcp.CreatedSession{Platform: "opencode", SessionID: "ses-new", Directory: "/src/ocman"}) {
		t.Fatalf("CreateSession = %#v, %v", got, err)
	}
	if ensured != "/src/ocman" || created.Directory != "/src/ocman" || created.Port != "6620" {
		t.Fatalf("ensured = %q, created = %#v", ensured, created)
	}
	if sent.SessionID != "ses-new" || sent.Message != "go" || sent.Model != "p/m" || sent.Agent != "plan" {
		t.Fatalf("sent = %#v", sent)
	}
	callerModel = "current"
	for _, directory := range []string{"", "/src/ocman"} {
		for _, model := range []string{"", "p/explicit"} {
			want := model
			if want == "" {
				want = "p/current"
			}
			_, err := svc.CreateSession(t.Context(), internalmcp.CreateSessionRequest{Prompt: "inherit", Directory: directory, Platform: "opencode", SessionID: "ses-caller", Model: model})
			if err != nil || sent.Model != want {
				t.Fatalf("directory %q, model %q: sent %#v, err %v", directory, model, sent, err)
			}
		}
	}

	// Explicit directory, no caller: local opencode, directory kept as given.
	if got, err := svc.CreateSession(context.Background(), internalmcp.CreateSessionRequest{Prompt: "go", Directory: "/src/.worktrees/ocman/feat-y"}); err != nil || got.Directory != "/src/.worktrees/ocman/feat-y" || ensured != "/src/ocman" {
		t.Fatalf("explicit directory = %#v, %v, ensured %q", got, err, ensured)
	}

	if _, err := svc.CreateSession(context.Background(), internalmcp.CreateSessionRequest{Prompt: "go", Platform: "opencode", SessionID: "missing"}); !errors.Is(err, platforms.ErrNotFound) {
		t.Fatalf("missing caller err = %v", err)
	}
	if _, err := svc.CreateSession(context.Background(), internalmcp.CreateSessionRequest{Prompt: "go", Directory: "/repo", Platform: "nope", SessionID: "x"}); !errors.Is(err, internalmcp.ErrInvalidSessionCreate) {
		t.Fatalf("unknown platform err = %v", err)
	}
	if _, err := svc.CreateSession(context.Background(), internalmcp.CreateSessionRequest{Prompt: "go", Directory: "/repo", Platform: "r-gone:opencode", SessionID: "x"}); !errors.Is(err, internalmcp.ErrInvalidSessionCreate) {
		t.Fatalf("disconnected remote err = %v", err)
	}

	sendErr = errors.New("send failed")
	if got, err := svc.CreateSession(context.Background(), internalmcp.CreateSessionRequest{Prompt: "go", Directory: "/repo"}); err == nil || got.SessionID != "ses-new" {
		t.Fatalf("send failure = %#v, %v", got, err)
	}
}

func TestMCPCreateSessionRemote(t *testing.T) {
	srv, reg := newSessionsTestServer(t)
	owner := &autoWorktreeOwner{inherit: func(ctx context.Context, req hostsvc.WorktreeSessionRequest, checkout string) bool {
		available, err := srv.sessions.ModelAvailable(ctx, "r-machine:opencode", platforms.DirectoryCatalogRequest{Directory: checkout, ModelsOnly: true}, req.InheritModel)
		if err != nil {
			t.Fatal(err)
		}
		return available
	}}
	srv.hostRouter = hostsvc.NewRouter(nil)
	srv.hostRouter.RegisterRemote("machine", owner)
	var sent platforms.SendMessageRequest
	reg.Register(&fakePlatform{PlatformID: "r-machine:opencode", DirectoryCatalogFn: func(req platforms.DirectoryCatalogRequest) (*platforms.DirectoryCatalog, error) {
		if req.Directory == "/remote/worktree" {
			return mcpTestCatalog("p/remote-current", "p/project")(req)
		}
		return mcpTestCatalog("p/project")(req)
	}, SessionFn: func(id string) (*platforms.SessionDetail, error) {
		return &platforms.SessionDetail{Session: &db.Session{ID: id, Directory: "/remote/repo"}, DefaultModel: "p/remote-current"}, nil
	}, SendMessageFn: func(req platforms.SendMessageRequest) error {
		sent = req
		return nil
	}})
	if err := srv.stateDB.SetProjectSettings(t.Context(), "/remote/repo", state.ProjectSettings{Models: []string{"p/project"}}); err != nil {
		t.Fatal(err)
	}
	useWorktree := true
	got, err := (sessionMCPService{srv}).CreateSession(t.Context(), internalmcp.CreateSessionRequest{
		Prompt: "fix it", Title: "Fix", Directory: "/remote/repo", Platform: "r-machine:opencode", Worktree: &useWorktree,
	})
	if err != nil || got.Platform != "r-machine:opencode" || got.Directory != "/remote/worktree" || got.SessionID != "child" {
		t.Fatalf("remote create = %#v, %v", got, err)
	}
	if owner.request.ProjectDir != "/remote/repo" || owner.request.Title != "Fix" || sent.Model != "p/project" || sent.Agent != "build" || sent.SessionID != "child" {
		t.Fatalf("remote request = %#v, sent %#v", owner.request, sent)
	}
	_, err = (sessionMCPService{srv}).CreateSession(t.Context(), internalmcp.CreateSessionRequest{
		Prompt: "inherit", Directory: "/remote/repo", Platform: "r-machine:opencode", SessionID: "caller", Worktree: &useWorktree,
	})
	if err != nil || sent.Model != "p/remote-current" {
		t.Fatalf("remote inheritance = %#v, %v", sent, err)
	}
	if owner.request.InheritModel != "p/remote-current" || owner.request.Creation.Model != "p/project" {
		t.Fatalf("remote candidate and fallback = %#v, %#v", owner.request, owner.request.Creation)
	}
	creator, err := srv.stateDB.GetSessionCreator(t.Context(), "r-machine:opencode", "child")
	if err != nil || creator == nil || creator.CreatorPlatform != "r-machine:opencode" || creator.CreatorSessionID != "caller" {
		t.Fatalf("remote creator = %#v, %v", creator, err)
	}
	// An older owner omits the inheritance receipt and uses the fallback.
	owner.inherit = nil
	_, err = (sessionMCPService{srv}).CreateSession(t.Context(), internalmcp.CreateSessionRequest{
		Prompt: "inherit", Directory: "/remote/repo", Platform: "r-machine:opencode", SessionID: "caller", Worktree: &useWorktree,
	})
	if err != nil || sent.Model != "p/project" {
		t.Fatalf("remote fallback = %#v, %v", sent, err)
	}
}

func TestMCPCallerModel(t *testing.T) {
	for _, test := range []struct{ name, data, fallback, want string }{
		{"assistant", `{"providerID":"p","modelID":"current"}`, "p/default", "p/current"},
		{"user", `{"model":{"providerID":"p","modelID":"current"}}`, "p/default", "p/current"},
		{"malformed", `{`, "p/default", "p/default"},
		{"missing model", `{"providerID":"p"}`, "p/default", "p/default"},
		{"no default", `{}`, "", ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			got := mcpCallerModel(&platforms.SessionDetail{DefaultModel: test.fallback, Messages: []db.Message{{Data: []byte(test.data)}}})
			if got != test.want {
				t.Fatalf("model = %q, want %q", got, test.want)
			}
		})
	}
}

func TestMCPWorktreeEligibility(t *testing.T) {
	for _, test := range []struct {
		name string
		host mcpCreateHost
		want bool
	}{
		{name: "unsupported"},
		{name: "non repo", host: mcpCreateHost{capable: true, treesErr: git.ErrNotARepo}},
		{name: "no base", host: mcpCreateHost{capable: true}},
		{name: "eligible", host: mcpCreateHost{capable: true, base: "main"}, want: true},
		{name: "linked", host: mcpCreateHost{capable: true, base: "main", trees: []git.Worktree{{Path: "/repo"}}}},
		{name: "main", host: mcpCreateHost{capable: true, base: "main", trees: []git.Worktree{{Path: "/repo", Main: true}}}, want: true},
		{name: "list error", host: mcpCreateHost{capable: true, treesErr: errors.New("list failed")}},
		{name: "base error", host: mcpCreateHost{capable: true, baseErr: errors.New("base failed")}},
	} {
		t.Run(test.name, func(t *testing.T) {
			got, err := mcpWorktreeEligible(t.Context(), &test.host, "/repo/sub")
			wantErr := test.host.treesErr
			if errors.Is(wantErr, git.ErrNotARepo) {
				wantErr = nil
			}
			if test.host.baseErr != nil {
				wantErr = test.host.baseErr
			}
			if got != test.want || !errors.Is(err, wantErr) {
				t.Fatalf("eligible = %v, %v", got, err)
			}
		})
	}
}
