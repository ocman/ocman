package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ocman/ocman/internal/git"
	"github.com/ocman/ocman/internal/gitexec"
	"github.com/ocman/ocman/internal/hostsvc"
	"github.com/ocman/ocman/internal/testutil"
)

func callWorktreesTool(t *testing.T, s *Server, args map[string]any) (string, bool) {
	t.Helper()
	body, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{
		"name": "worktrees", "arguments": args, "_meta": map[string]any{"ai.opencode/sessionID": "native-caller"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(string(body)))
	req.RemoteAddr = "127.0.0.1:1"
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	rec := httptest.NewRecorder()
	s.mcpHandler().ServeHTTP(rec, req)
	var response struct {
		Result struct {
			IsError bool `json:"isError"`
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
		} `json:"result"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil || len(response.Result.Content) != 1 {
		t.Fatalf("worktrees: %d %s", rec.Code, rec.Body)
	}
	return strings.ReplaceAll(response.Result.Content[0].Text, `": `, `":`), response.Result.IsError
}

// The whole path from MCP to git, on a repository this test creates.
func TestWorktreesToolRemovesThroughTheRealHost(t *testing.T) {
	testutil.RequireGit(t)
	s, _, _, _ := provenanceFixture(t)
	s.hostRouter = hostsvc.NewRouter(s.newLocalHost())
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	repo := filepath.Join(root, "repo")
	run := func(args ...string) {
		t.Helper()
		args = append([]string{"-c", "user.name=t", "-c", "user.email=t@e"}, args...)
		if out, err := gitexec.Command(t.Context(), args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	run("init", "-b", "main", repo)
	run("-C", repo, "commit", "--allow-empty", "-m", "init")
	created, err := git.CreateWorktree(t.Context(), git.CreateWorktreeRequest{RepoRoot: repo, Branch: "topic", NewBranch: true, BaseRef: "HEAD"})
	if err != nil {
		t.Fatal(err)
	}
	args := map[string]any{"action": "remove", "directory": repo, "remote_id": "local", "path": created.Path}

	notes := filepath.Join(created.Path, "notes")
	if err := os.WriteFile(notes, []byte("unfinished"), 0o600); err != nil {
		t.Fatal(err)
	}
	if text, failed := callWorktreesTool(t, s, args); !failed || !strings.Contains(text, `"guard":"dirty"`) {
		t.Fatalf("dirty removal = %s", text)
	}
	list := map[string]any{"action": "list", "directory": repo, "remote_id": "local"}
	if text, failed := callWorktreesTool(t, s, list); failed || !strings.Contains(text, `"state":"dirty"`) || !strings.Contains(text, created.Path) {
		t.Fatalf("list = %s", text)
	}
	if err := os.Remove(notes); err != nil {
		t.Fatal(err)
	}
	if text, failed := callWorktreesTool(t, s, args); failed || !strings.Contains(text, `"removed":true`) {
		t.Fatalf("clean removal = %s", text)
	}
	if _, err := os.Stat(created.Path); !os.IsNotExist(err) {
		t.Fatalf("checkout still there: %v", err)
	}
	run("-C", repo, "rev-parse", "--verify", "refs/heads/topic")
}

func TestWorktreesToolRefusesADisconnectedOwner(t *testing.T) {
	s, _, _, _ := provenanceFixture(t)
	for _, action := range []string{"list", "remove"} {
		args := map[string]any{"action": action, "directory": "/repo", "remote_id": "gone"}
		if action == "remove" {
			args["path"] = "/.worktrees/repo/topic"
		}
		if text, failed := callWorktreesTool(t, s, args); !failed || !strings.Contains(text, "not connected") {
			t.Errorf("%s = %s", action, text)
		}
	}
}
