package pluginsmod

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"testing"

	"github.com/ocman/ocman/internal/git"
	"github.com/ocman/ocman/internal/hostsvc"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/sessioncatalog"
	"github.com/ocman/ocman/internal/state"
	plugins "github.com/ocman/ocman/sdk/protocol"
)

type worktreeTestHost struct {
	modelTestHost
	requests []hostsvc.WorktreeSessionRequest
	err      error
}

func (h *worktreeTestHost) CreateWorktreeSession(_ context.Context, req hostsvc.WorktreeSessionRequest) (*hostsvc.WorktreeSessionResult, error) {
	h.requests = append(h.requests, req)
	if h.err != nil {
		return nil, h.err
	}
	return &hostsvc.WorktreeSessionResult{SessionID: "worktree-session", WorktreePath: "/worktrees/feature", Branch: req.Branch}, nil
}

func managedModule(t *testing.T, host hostsvc.Host, sessions Sessions, sent *[]platforms.SendMessageRequest) *Module {
	t.Helper()
	create, lookup := localPlatforms("opencode")
	return &Module{store: new(state.DB), plugins: openPluginStore(t), deps: Deps{
		Local: func() hostsvc.Host { return host }, Sessions: sessions, CreatePlatform: create, Platform: lookup,
		Enqueue: func(_ context.Context, _ string, _ bool, req platforms.SendMessageRequest) error {
			*sent = append(*sent, req)
			return nil
		},
	}}
}

func TestWorktreeRunUsesHostCheckoutWithPinnedRules(t *testing.T) {
	const pluginID = "org.example.builder"
	host, creator, project := new(worktreeTestHost), new(sourceTestSessions), t.TempDir()
	var sent []platforms.SendMessageRequest
	m := managedModule(t, host, creator, &sent)
	params := plugins.SessionRunParams{
		Prompt: "Build it", Archived: true,
		Worktree: &plugins.SessionWorktree{Branch: "feature", BaseRef: "main", MustCreate: true},
		PermissionRules: []plugins.SessionPermissionRule{
			{Permission: "edit", Pattern: "*", Action: "allow"},
			{Permission: "edit", Pattern: "/other/**", Action: "deny"},
		},
	}
	for range 2 { // The second run replays the receipt.
		id, err := m.startSessionRun(t.Context(), pluginID, plugins.Config{Project: project}, params, project, "build-1")
		if err != nil || id != "worktree-session" {
			t.Fatalf("run: %q %v", id, err)
		}
	}
	if len(host.requests) != 1 || creator.created != 0 || len(sent) != 1 || sent[0].SessionID != "worktree-session" {
		t.Fatalf("worktrees=%d project sessions=%d prompts=%+v", len(host.requests), creator.created, sent)
	}
	req := host.requests[0]
	if req.Platform != "opencode" || req.ProjectDir != project || req.Branch != "feature" || req.BaseRef != "main" || !req.NewBranch || !req.MustCreateBranch {
		t.Fatalf("checkout: %+v", req)
	}
	if req.Creation == nil || req.Creation.Origin != string(sessioncatalog.Plugin) || req.Creation.OriginID != pluginID || !req.Creation.Archived {
		t.Fatalf("session identity: %+v", req.Creation)
	}
	want := []platforms.PermissionRule{{Permission: "edit", Pattern: "*", Action: "allow"}, {Permission: "edit", Pattern: "/other/**", Action: "deny"}}
	if !reflect.DeepEqual(req.PermissionRules, want) {
		t.Fatalf("rules: %+v", req.PermissionRules)
	}
	if owner, linked, err := m.plugins.GetPluginSessionPlugin(t.Context(), "opencode", "worktree-session"); err != nil || !linked || owner != pluginID {
		t.Fatalf("link: %q %v %v", owner, linked, err)
	}
}

func TestWorktreeRunReportsBranchConflicts(t *testing.T) {
	for cause, want := range map[error]plugins.ErrorCategory{
		git.ErrBranchAlreadyExists:          plugins.ErrorConflict,
		git.ErrBranchCheckedOutElsewhere:    plugins.ErrorConflict,
		git.ErrPathConflict:                 plugins.ErrorConflict,
		errors.New("git failed on /secret"): plugins.ErrorInternal,
	} {
		t.Run(cause.Error(), func(t *testing.T) {
			var sent []platforms.SendMessageRequest
			project := t.TempDir()
			m := managedModule(t, &worktreeTestHost{err: fmt.Errorf("worktree: %w", cause)}, new(sourceTestSessions), &sent)
			params := plugins.SessionRunParams{Prompt: "Build it", Worktree: &plugins.SessionWorktree{Branch: "feature"}}
			_, err := m.startSessionRun(t.Context(), "org.example.builder", plugins.Config{Project: project}, params, project, "build-1")
			if err == nil || plugins.RequestError(err).Category != want || len(sent) != 0 {
				t.Fatalf("got %v with %d prompts, want %s", err, len(sent), want)
			}
		})
	}
}

func TestProjectRunPinsPluginRules(t *testing.T) {
	var sent []platforms.SendMessageRequest
	creator, project := new(sourceTestSessions), t.TempDir()
	m := managedModule(t, modelTestHost{}, creator, &sent)
	params := plugins.SessionRunParams{Prompt: "Plan it", PermissionRules: []plugins.SessionPermissionRule{{Permission: "edit", Pattern: "*", Action: "deny"}}}
	if _, err := m.startSessionRun(t.Context(), "org.example.builder", plugins.Config{Project: project}, params, project, "plan-1"); err != nil {
		t.Fatal(err)
	}
	if want := []platforms.PermissionRule{{Permission: "edit", Pattern: "*", Action: "deny"}}; !reflect.DeepEqual(creator.rules, want) {
		t.Fatalf("rules: %+v", creator.rules)
	}
}
