package prworkflow

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"

	mcplib "github.com/mark3labs/mcp-go/mcp"
)

func toolRequest(args map[string]any) mcplib.CallToolRequest {
	var req mcplib.CallToolRequest
	req.Params.Arguments = args
	return req
}

func TestPRToolRoutes(t *testing.T) {
	for _, tc := range []struct{ action, method, path, bodyAction string }{
		{"upstreams", "GET", "/api/project/upstreams", ""},
		{"list", "GET", "/api/project/prs", ""},
		{"checks", "GET", "/api/session/s1/pull-request-checks", ""},
		{"mergeability", "GET", "/api/project/pr-mergeability", ""},
		{"launch", "POST", "/api/project/handle", "review"},
		{"linked", "GET", "/api/session/s1/pull-requests", ""},
		{"link", "POST", "/api/session/s1/pull-requests", "link"},
		{"unlink", "POST", "/api/session/s1/pull-requests", "unlink"},
		{"watch", "POST", "/api/session/s1/pull-requests", "watch"},
		{"unwatch", "POST", "/api/session/s1/pull-requests", "unwatch"},
		{"feedback", "POST", "/api/session/s1/pull-request-feedback", "feedback"},
		{"checks_prompt", "POST", "/api/session/s1/pull-request-feedback", "checks"},
		{"conflicts_prompt", "POST", "/api/session/s1/pull-request-feedback", "conflicts"},
	} {
		t.Run(tc.action, func(t *testing.T) {
			args := map[string]any{"action": tc.action, "directory": "/src/a b", "remote_id": "box", "remote": "origin", "session_id": "s1", "platform": "r-box:opencode", "host": "github.com", "repo": "a/b", "number": float64(42), "sha": "abc", "state": "all", "mine": "alice", "page": float64(2), "refresh": true, "mode": "worktree", "task": "review", "fetchHead": true}
			if tc.action == "link" {
				delete(args, "host")
				delete(args, "repo")
			}
			method, path, body, err := prToolRequest(tc.action, toolRequest(args))
			if err != nil {
				t.Fatal(err)
			}
			u, err := url.Parse(path)
			if err != nil || method != tc.method || u.Path != tc.path {
				t.Fatalf("%s %s %v", method, path, err)
			}
			q := u.Query()
			if q.Get("dir") != "/src/a b" || q.Get("remoteId") != "box" || q.Get("platform") != "r-box:opencode" || q.Get("refresh") != "1" || q.Get("number") != "42" || q.Get("page") != "2" {
				t.Fatalf("query: %v", q)
			}
			var payload map[string]any
			if err := json.Unmarshal(body, &payload); err != nil {
				t.Fatal(err)
			}
			if method == "POST" && payload["action"] != tc.bodyAction {
				t.Fatalf("payload: %s", body)
			}
			if tc.action == "launch" && payload["type"] != "pr" {
				t.Fatalf("not PR-only: %s", body)
			}
			if _, ok := payload["fetchHead"]; ok {
				t.Fatal("MCP bypassed fetch confirmation")
			}
		})
	}
}

func TestPRToolValidation(t *testing.T) {
	for _, tc := range []struct {
		name, action string
		args         map[string]any
	}{
		{"unknown", "merge", nil},
		{"project owner", "list", map[string]any{"directory": "/repo"}},
		{"project directory", "upstreams", map[string]any{"remote_id": "local"}},
		{"remote", "list", map[string]any{"directory": "/repo", "remote_id": "local"}},
		{"sha", "checks", map[string]any{"directory": "/repo", "remote_id": "local", "remote": "origin"}},
		{"empty session", "linked", map[string]any{"session_id": ""}},
		{"session slash", "linked", map[string]any{"session_id": "a/b"}},
		{"session escape", "linked", map[string]any{"session_id": "%2e%2e"}},
		{"session query", "linked", map[string]any{"session_id": "s?platform=other"}},
		{"session dots", "linked", map[string]any{"session_id": ".."}},
		{"session whitespace", "linked", map[string]any{"session_id": " s"}},
		{"platform", "linked", map[string]any{"session_id": "s1"}},
		{"string", "linked", map[string]any{"session_id": "s1", "platform": "opencode", "state": 1}},
		{"refresh", "linked", map[string]any{"session_id": "s1", "platform": "opencode", "refresh": "yes"}},
		{"page", "linked", map[string]any{"session_id": "s1", "platform": "opencode", "page": 0.5}},
		{"no number", "link", map[string]any{"session_id": "s1", "platform": "opencode", "remote": "origin"}},
		{"negative number", "link", map[string]any{"session_id": "s1", "platform": "opencode", "remote": "origin", "number": -1.0}},
		{"fraction number", "link", map[string]any{"session_id": "s1", "platform": "opencode", "remote": "origin", "number": 1.5}},
		{"huge number", "link", map[string]any{"session_id": "s1", "platform": "opencode", "remote": "origin", "number": 1e50}},
		{"bad task", "launch", map[string]any{"directory": "/repo", "remote_id": "local", "remote": "origin", "platform": "opencode", "mode": "session", "task": "merge", "number": float64(1)}},
		{"checks session path", "checks", map[string]any{"session_id": "a/b", "platform": "opencode", "host": "github.com", "repo": "a/b", "number": float64(1)}},
		{"detail", "linked", map[string]any{"session_id": "s1", "platform": "opencode", "detail": "yes"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, _, _, err := prToolRequest(tc.action, toolRequest(tc.args)); err == nil {
				t.Fatal("expected validation error")
			}
		})
	}
}

func TestPRToolResults(t *testing.T) {
	for _, tc := range []struct {
		name string
		code int
		body string
		fail bool
	}{
		{"JSON", 200, `{"prs":[]}`, false},
		{"no content", 204, "", false},
		{"bad JSON", 200, "not JSON", true},
		{"owner disconnected", 503, "Session owner disconnected", true},
		{"rate limit", 429, `{"error":"rate_limited"}`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Content-Type") != "application/json" {
					t.Error("missing JSON header")
				}
				w.WriteHeader(tc.code)
				_, _ = w.Write([]byte(tc.body))
			})
			result := handlePRTool(t.Context(), h, toolRequest(map[string]any{"action": "upstreams", "directory": "/repo", "remote_id": "local"}))
			if result.IsError != tc.fail {
				t.Fatalf("result: %+v", result)
			}
		})
	}
	badLinked := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("not JSON")) })
	if result := handlePRTool(t.Context(), badLinked, toolRequest(map[string]any{"action": "linked", "session_id": "s1", "platform": "opencode"})); !result.IsError {
		t.Fatalf("invalid linked response accepted: %+v", result)
	}
	for _, args := range []map[string]any{nil, {"action": "bad"}, {"action": "help"}, {"action": "linked", "session_id": "s\n1", "platform": "opencode"}} {
		result := handlePRTool(t.Context(), nil, toolRequest(args))
		if result.IsError != (args["action"] != "help") {
			t.Fatalf("result: %+v", result)
		}
	}
}

func TestPRToolSessionLifecycle(t *testing.T) {
	x := newFixture(t)
	tools := x.m.Tools()
	if len(tools) != 1 || tools[0].Tool.Name != "pull_requests" {
		t.Fatalf("tools: %+v", tools)
	}
	call := func(action string, fail bool) *mcplib.CallToolResult {
		t.Helper()
		args := map[string]any{"action": action, "session_id": "s1", "platform": "r-box:opencode", "host": "github.com", "repo": "team/repo", "number": float64(42)}
		result, err := tools[0].Handler(t.Context(), toolRequest(args))
		if err != nil || result.IsError != fail {
			t.Fatalf("%s: %+v %v", action, result, err)
		}
		return result
	}
	assertLinked := func(watching bool) {
		t.Helper()
		result := call("link", false)
		var receipt struct {
			Link
			Status  string `json:"status"`
			Message string `json:"message"`
		}
		text := result.Content[0].(mcplib.TextContent).Text
		if err := json.Unmarshal([]byte(text), &receipt); err != nil {
			t.Fatal(err)
		}
		if receipt.Status != "linked" || !strings.Contains(receipt.Message, "No follow-up lookup is needed") ||
			receipt.Platform != "r-box:opencode" || receipt.SessionID != "s1" || receipt.Number != 42 ||
			receipt.Remote.Host != "github.com" || receipt.Remote.Repo != "team/repo" ||
			receipt.PR.URL != "https://github.com/team/repo/pull/42" || receipt.Watching != watching {
			t.Fatalf("unexpected link receipt: %s", text)
		}
		if saved := x.only(t); saved.Number != receipt.Number || saved.Remote.Repo != receipt.Remote.Repo || saved.Watching != watching {
			t.Fatalf("link was not saved as confirmed: %+v", saved)
		}
	}
	assertLinked(false)
	call("watch", false)
	if !x.only(t).Watching {
		t.Fatal("watch not persisted")
	}
	assertLinked(true)
	call("linked", false)
	for _, action := range []string{"feedback", "checks_prompt", "conflicts_prompt"} {
		result := call(action, false)
		text := result.Content[0].(mcplib.TextContent).Text
		if !strings.Contains(text, "prompt") || len(x.sent) != 0 {
			t.Fatalf("draft action sent a message or lacked prompt: %s", text)
		}
	}
	x.ownerErr = errors.New("disconnected")
	call("feedback", true)
	x.ownerErr = nil
	call("unwatch", false)
	if x.only(t).Watching {
		t.Fatal("watch still active")
	}
	call("unlink", false)
	call("watch", true)
	call("linked", false)
	x.m.d.DB = nil
	if result := call("link", true); strings.Contains(result.Content[0].(mcplib.TextContent).Text, `"status": "linked"`) {
		t.Fatalf("failed link returned a success receipt: %+v", result)
	}
}

func TestPRToolLinkRejectsMissingReceipt(t *testing.T) {
	for _, tc := range []struct {
		name string
		code int
		body string
	}{
		{"no content", http.StatusNoContent, ""},
		{"invalid JSON", http.StatusOK, "not JSON"},
		{"missing link", http.StatusOK, `{}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.code)
				_, _ = w.Write([]byte(tc.body))
			})
			result := handlePRTool(t.Context(), h, toolRequest(map[string]any{"action": "link", "session_id": "s1", "platform": "opencode", "remote": "origin", "number": float64(42)}))
			if !result.IsError {
				t.Fatalf("confirmed a missing link: %+v", result)
			}
		})
	}
}

func TestPRToolLaunchTasks(t *testing.T) {
	for task, valid := range map[string]bool{"handle": true, "review": true, "feedback": true, "checks": true, "conflicts": true, "merge": false, "": false} {
		args := map[string]any{"action": "launch", "directory": "/src/a", "remote_id": "local", "remote": "origin", "platform": "opencode", "number": float64(42), "mode": "worktree", "task": task}
		_, _, body, err := prToolRequest("launch", toolRequest(args))
		if (err == nil) != valid || (valid && !strings.Contains(string(body), `"action":"`+task+`"`)) {
			t.Errorf("task %q: body = %s, err = %v", task, body, err)
		}
	}
}
