package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/gitexec"
	"github.com/ocman/ocman/internal/hostsvc"
	"github.com/ocman/ocman/internal/platforms"
	claudeprovider "github.com/ocman/ocman/internal/platforms/claude/provider"
	"github.com/ocman/ocman/internal/platforms/claude/provider/claudetest"
	"github.com/ocman/ocman/internal/platforms/provider"
	"github.com/ocman/ocman/internal/state"
)

// claudeTestPlatform mirrors main's claudePlatform: the generic adapter plus
// the in-process runtime ensure and the `claude -p` worktree namer. These
// workflow tests run without ingestion, so the double answers browsing from
// the supervisor's own pages; production reads them from statev2.
type claudeTestPlatform struct {
	*provider.Adapter
	cli string
}

func (p claudeTestPlatform) Session(ctx context.Context, id string, limit, offset int) (*platforms.SessionDetail, error) {
	return p.RuntimeDetail(ctx, id, limit, offset)
}
func (p claudeTestPlatform) Owns(_ context.Context, id string) bool { return p.Knows(id) }
func (p claudeTestPlatform) SessionsInactiveBefore(ctx context.Context, cutoff int64) ([]db.SessionArchiveCandidate, error) {
	rows, err := p.Sessions(ctx, "", 0)
	var out []db.SessionArchiveCandidate
	for _, row := range rows {
		if row.TimeUpdated < cutoff {
			out = append(out, db.SessionArchiveCandidate{ID: row.ID, TimeUpdated: row.TimeUpdated})
		}
	}
	return out, err
}
func (claudeTestPlatform) SessionChanges(context.Context, string) (*platforms.SessionChanges, error) {
	return nil, platforms.ErrUnsupported
}
func (claudeTestPlatform) SessionInfo(context.Context, string) (*platforms.SessionInfo, error) {
	return nil, platforms.ErrUnsupported
}
func (p claudeTestPlatform) DirectoryCatalog(ctx context.Context, req platforms.DirectoryCatalogRequest) (*platforms.DirectoryCatalog, error) {
	return p.LiveDirectoryCatalog(ctx, req)
}
func (p claudeTestPlatform) sessionCatalog(ctx context.Context, id string) (*platforms.DirectoryCatalog, error) {
	detail, err := p.RuntimeDetail(ctx, id, 1, 0)
	if err != nil {
		return nil, err
	}
	return p.LiveDirectoryCatalog(ctx, platforms.DirectoryCatalogRequest{Directory: detail.Session.Directory})
}
func (p claudeTestPlatform) AgentCatalog(context.Context, string) ([]platforms.AgentCatalogEntry, error) {
	return nil, platforms.ErrUnsupported
}
func (p claudeTestPlatform) SlashCommands(ctx context.Context, id string) ([]platforms.SlashCommandEntry, error) {
	catalog, err := p.sessionCatalog(ctx, id)
	if err != nil {
		return nil, err
	}
	return catalog.Commands, nil
}
func (p claudeTestPlatform) SessionModels(ctx context.Context, id string) (*platforms.SessionModelsResponse, error) {
	catalog, err := p.sessionCatalog(ctx, id)
	if err != nil {
		return nil, err
	}
	return catalog.Models, nil
}

func (claudeTestPlatform) EnsureRuntime(_ context.Context, dir string) (*hostsvc.EnsureRuntimeResult, error) {
	return &hostsvc.EnsureRuntimeResult{RepoRoot: dir}, nil
}

func (p claudeTestPlatform) WorktreeName(ctx context.Context, dir, prompt string) (string, error) {
	return claudeprovider.WorktreeName(ctx, "", p.cli, dir, prompt)
}

// newClaudeServer serves the Claude provider with the fake CLI replaying
// plain.jsonl and wires it into a server whose local host is the real one.
func newClaudeServer(t *testing.T) (*Server, *provider.Adapter, string) {
	t.Helper()
	bin := claudetest.Binary(t)
	t.Setenv("FAKE_CLAUDE_FIXTURE", claudetest.Fixture("plain.jsonl"))
	t.Setenv("FAKE_CLAUDE_PRINT", "Fix the login redirect\n")
	dir, err := os.MkdirTemp("", "ocl-") // short: unix socket path limit
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	config := filepath.Join(dir, "config")
	if err := os.MkdirAll(config, 0o700); err != nil {
		t.Fatal(err)
	}
	sup, err := claudeprovider.NewSupervisor(t.Context(), claudeprovider.Options{
		IndexPath: filepath.Join(dir, "claude-index.db"), ConfigDir: config, CLI: bin, Sweep: time.Hour,
		MaxProcs: 4, IdleTimeout: time.Minute,
	}, filepath.Join(dir, "spool"))
	if err != nil {
		t.Fatal(err)
	}
	socket := filepath.Join(dir, "s")
	go func() { _ = sup.Serve(t.Context(), socket) }()
	var adapter *provider.Adapter
	for deadline := time.Now().Add(5 * time.Second); adapter == nil; time.Sleep(10 * time.Millisecond) {
		if adapter, err = provider.New(t.Context(), socket); err != nil && time.Now().After(deadline) {
			t.Fatal(err)
		}
	}
	t.Cleanup(adapter.Close)
	rules, err := provider.OpenRules("")
	if err != nil {
		t.Fatal(err)
	}
	adapter.SetRules(rules)
	srv, reg := newSessionsTestServer(t)
	reg.Register(claudeTestPlatform{Adapter: adapter, cli: bin})
	srv.hostRouter = hostsvc.NewRouter(srv.newLocalHost())
	srv.watchProviderPrompts(t.Context(), new(sync.WaitGroup))
	return srv, adapter, bin
}

func claudeRepo(t *testing.T) string {
	t.Helper()
	repo := filepath.Join(t.TempDir(), "repo")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	gitInitForServerTest(t, repo)
	repo, _ = filepath.EvalSymlinks(repo)
	return repo
}

func waitClaude(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(15 * time.Second); !ok(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
	}
}

func claudeSessionDir(t *testing.T, adapter *provider.Adapter, id string) string {
	t.Helper()
	detail, err := adapter.RuntimeDetail(t.Context(), id, 0, 0)
	if err != nil || detail == nil || detail.Session == nil {
		t.Fatalf("session %s: %+v, %v", id, detail, err)
	}
	return detail.Session.Directory
}

func gitBranches(t *testing.T, repo string) string {
	t.Helper()
	out, err := gitexec.Command(t.Context(), "-C", repo, "branch", "--format=%(refname:short)").Output()
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

// /wt with an automatic name creates the Claude session in the new worktree,
// sends the first message there, and names the branch with `claude -p`.
func TestClaudeWorktreeCreateAndLaunch(t *testing.T) {
	srv, adapter, _ := newClaudeServer(t)
	repo := claudeRepo(t)
	body, _ := json.Marshal(map[string]any{"projectDir": repo, "autoName": true, "prompt": "fix the login redirect",
		"platform": "claudecode", "remoteId": "local", "send": map[string]any{"message": "Reply with exactly SPIKE_OK."}})
	w := httptest.NewRecorder()
	srv.handleWorktreeCreateAndLaunch(w, httptest.NewRequest(http.MethodPost, "/api/worktree/create-and-launch", strings.NewReader(string(body))))
	var res struct {
		SessionID, Platform, WorktreePath, Branch, FirstMessageError string
		FirstMessageSent                                             bool
	}
	if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil || w.Code != http.StatusOK {
		t.Fatalf("create = %d %s", w.Code, w.Body.String())
	}
	if res.Platform != "claudecode" || !res.FirstMessageSent || !strings.HasPrefix(res.Branch, "session-") {
		t.Fatalf("result = %+v", res)
	}
	if !strings.Contains(res.WorktreePath, filepath.Join(".worktrees", "repo")) {
		t.Fatalf("worktree path = %q", res.WorktreePath)
	}
	if dir := claudeSessionDir(t, adapter, res.SessionID); dir != res.WorktreePath {
		t.Fatalf("session directory = %q, want %q", dir, res.WorktreePath)
	}
	suffix := strings.TrimPrefix(res.Branch, "session-")
	waitClaude(t, "claude-named branch", func() bool {
		return strings.Contains(gitBranches(t, repo), "fix-the-login-redirect-"+suffix)
	})
}

// /wt from a Claude session splits onto Claude even when the default
// platform is another one.
func TestClaudeWorktreeFromParentSession(t *testing.T) {
	srv, adapter, _ := newClaudeServer(t)
	repo := claudeRepo(t)
	parent, err := adapter.CreateSession(t.Context(), platforms.CreateSessionRequest{Directory: repo})
	if err != nil {
		t.Fatal(err)
	}
	if err := srv.stateDB.SetSetting(t.Context(), state.DefaultPlatformSetting, "opencode"); err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	srv.handleWorktreeCreateAndLaunch(w, httptest.NewRequest(http.MethodPost, "/api/worktree/create-and-launch",
		strings.NewReader(`{"projectDir":"`+repo+`","branch":"split","newBranch":true,"baseRef":"main","parentSessionId":"`+parent.ID+`"}`)))
	var res struct{ SessionID, Platform, WorktreePath string }
	if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil || w.Code != http.StatusOK {
		t.Fatalf("create = %d %s", w.Code, w.Body.String())
	}
	if res.Platform != "claudecode" || claudeSessionDir(t, adapter, res.SessionID) != res.WorktreePath {
		t.Fatalf("result = %+v", res)
	}
}
