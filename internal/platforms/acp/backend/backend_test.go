package acpbackend

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	acp "github.com/coder/acp-go-sdk"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/mcpauth"
	"github.com/ocman/ocman/internal/platforms"
	acpexec "github.com/ocman/ocman/internal/platforms/acp"
	"github.com/ocman/ocman/internal/providerprotocol"
)

const fakeID = "3d6c69b6-e5d7-422d-87bf-70982a64edc4"
const foreignID = "77b74dc1-99aa-4973-97ac-b4ef5196d09b"

func TestFakeAgent(t *testing.T) {
	if os.Getenv("OCMAN_FAKE_AGY") != "1" {
		return
	}
	var c *acp.Connection
	ready := make(chan struct{})
	cancelTurn := make(chan struct{}, 1)
	c = acp.NewConnection(func(ctx context.Context, method string, raw json.RawMessage) (any, *acp.RequestError) {
		<-ready
		switch method {
		case "initialize":
			if os.Getenv("OCMAN_FAKE_AGY_QUOTA") == "1" {
				return json.RawMessage(`{"protocolVersion":1,"agentCapabilities":{"loadSession":true,"quota":{},"sessionCapabilities":{"resume":{}}}}`), nil
			}
			if os.Getenv("OCMAN_FAKE_AGY_LOAD_ONLY") == "1" {
				return json.RawMessage(`{"protocolVersion":1,"agentCapabilities":{"loadSession":true}}`), nil
			}
			if os.Getenv("OCMAN_FAKE_AGY_NO_IMAGES") == "1" {
				return json.RawMessage(`{"protocolVersion":1,"agentCapabilities":{"loadSession":true,"sessionCapabilities":{"resume":{}}}}`), nil
			}
			return json.RawMessage(`{"protocolVersion":1,"agentCapabilities":{"loadSession":true,"promptCapabilities":{"image":true},"sessionCapabilities":{"resume":{}}}}`), nil
		case "quota/status":
			return json.RawMessage(`{"pools":[{"poolId":"plan","meters":[{"meterId":"week","usedPercent":30,"window":"P7D"}]}]}`), nil
		case "session/new", "session/resume":
			if os.Getenv("OCMAN_FAKE_CHECK_MCP") == "1" {
				var req struct{ McpServers []acp.McpServer }
				if json.Unmarshal(raw, &req) != nil || len(req.McpServers) != 1 || req.McpServers[0].Http == nil {
					return nil, acp.NewInvalidParams(nil)
				}
				server := req.McpServers[0].Http
				caller := "draft"
				if method == "session/resume" {
					caller = fakeID
				}
				headers := http.Header{}
				for _, h := range server.Headers {
					headers.Set(h.Name, h.Value)
				}
				if server.Name != "ocman" || server.Url != "http://127.0.0.1:42/mcp" || headers.Get("Authorization") != "Bearer test-token" || headers.Get(mcpauth.CallerPlatformHeader) != platformID || headers.Get(mcpauth.CallerSessionHeader) != caller {
					return nil, acp.NewInvalidParams(nil)
				}
			}
			var p struct{ Cwd, SessionID string }
			cwd, _ := os.Getwd()
			_ = json.Unmarshal(raw, &p)
			if p.Cwd != cwd || (method == "session/resume" && p.SessionID != fakeID) {
				return nil, acp.NewInvalidParams(nil)
			}
			if method == "session/resume" {
				// A previous child still shutting down shares the native session.
				if _, err := os.Stat("exiting"); err == nil {
					return nil, acp.NewInternalError(nil)
				}
				if err := os.WriteFile("resumed", []byte(p.SessionID), 0600); err != nil {
					return nil, acp.NewInternalError(nil)
				}
			} else {
				switch os.Getenv("OCMAN_FAKE_AGY_ALLOCATION") {
				case "rpc-error":
					return nil, acp.NewInternalError(nil)
				case "invalid-id":
					return map[string]string{"sessionId": "not-a-uuid"}, nil
				}
			}
			return map[string]string{"sessionId": fakeID}, nil
		case "session/set_config_option":
			var p acp.SetSessionConfigOptionRequest
			if json.Unmarshal(raw, &p) != nil || p.ValueId == nil || string(p.ValueId.SessionId) != fakeID || string(p.ValueId.ConfigId) != "model" {
				return nil, acp.NewInvalidParams(nil)
			}
			if string(p.ValueId.Value) == "bad-model" {
				return nil, acp.NewInternalError(nil)
			}
			if err := os.WriteFile("selected-model", []byte(p.ValueId.Value), 0600); err != nil {
				return nil, acp.NewInternalError(nil)
			}
			return acp.SetSessionConfigOptionResponse{}, nil
		case "session/cancel":
			cancelTurn <- struct{}{}
			return nil, nil
		case "session/prompt":
			var p acp.PromptRequest
			if json.Unmarshal(raw, &p) != nil || len(p.Prompt) == 0 || string(p.SessionId) != fakeID {
				return nil, acp.NewInvalidParams(nil)
			}
			var text string
			for _, block := range p.Prompt {
				switch {
				case block.Text != nil:
					text = block.Text.Text
				case block.Image != nil && block.Image.Data != "" && block.Image.MimeType != "":
				default:
					return nil, acp.NewInvalidParams(nil)
				}
			}
			if text == "rpc-error" {
				return nil, acp.NewInternalError(map[string]string{"private": text})
			}
			for _, chunk := range []string{"first ", "second"} {
				_ = c.SendNotification(ctx, "session/update", map[string]any{"sessionId": fakeID, "update": map[string]any{
					"sessionUpdate": "agent_message_chunk", "content": map[string]string{"type": "text", "text": chunk},
				}})
			}
			if text == "abort" {
				<-cancelTurn
				return map[string]string{"stopReason": "cancelled"}, nil
			}
			if text == "ask" {
				permission := json.RawMessage(`{"sessionId":"` + fakeID + `","toolCall":{"toolCallId":"tool","kind":"execute","rawInput":{"command":"echo *"}},"options":[{"kind":"allow_once","name":"Allow this time","optionId":"one"},{"kind":"allow_always","name":"Allow natively","optionId":"always"}]}`)
				p, err := acp.SendRequest[acp.RequestPermissionResponse](c, ctx, "session/request_permission", permission)
				if err != nil || p.Outcome.Selected == nil || p.Outcome.Selected.OptionId != "one" {
					return nil, acp.NewInternalError(nil)
				}
				q := json.RawMessage(`{"mode":"form","sessionId":"` + fakeID + `","message":"Choose","requestedSchema":{"type":"object","properties":{"confirm":{"type":"boolean"}},"required":["confirm"]}}`)
				answer, err := acp.SendRequest[acp.CreateElicitationResponse](c, ctx, acp.ClientMethodElicitationCreate, q)
				if err != nil || answer.Accept == nil || answer.Accept.Content["confirm"].Boolean == nil || !*answer.Accept.Content["confirm"].Boolean {
					return nil, acp.NewInternalError(nil)
				}
			}
			return map[string]string{"stopReason": "end_turn"}, nil
		default:
			return nil, acp.NewMethodNotFound(method)
		}
	}, os.Stdout, os.Stdin)
	close(ready)
	<-c.Done()
	if _, err := os.Stat("exiting"); err == nil {
		time.Sleep(time.Second)
		_ = os.Remove("exiting")
	}
	os.Exit(0) // no Go test output on the protocol pipe
}

type testHistory struct{ snapshot *db.HistorySnapshot }

func (h *testHistory) HistorySnapshot(context.Context, string) (*db.HistorySnapshot, error) {
	return h.snapshot, nil
}

func testBackend(t *testing.T, opts Options) (*backend, func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	b, lock, err := open(ctx, opts)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	b.history = &testHistory{}
	// Fake histories answer at once, so waiting longer cannot change a result.
	b.timings = historyTimings{baseline: 500 * time.Millisecond, baselineRead: 100 * time.Millisecond, baselineRetry: 10 * time.Millisecond,
		settle: 50 * time.Millisecond, settleRetry: 10 * time.Millisecond, confirmQuiet: 10 * time.Millisecond, confirmRetry: 10 * time.Millisecond}
	return b, func() { cancel(); b.stop(); _ = lock.Close() }
}

func testOptions(t *testing.T) Options {
	t.Helper()
	dir := t.TempDir()
	return Options{Agent: agyAgent(), CLI: filepath.Join(dir, "fake-agy"), Root: filepath.Join(dir, "gemini", "managed"), Dir: dir,
		Spool: filepath.Join(dir, "spool"), StateDir: filepath.Join(dir, "state"), Version: "fake-v1"}
}

func installFakeAgent(t *testing.T, opts Options) {
	t.Helper()
	t.Setenv("OCMAN_FAKE_AGY", "1")
	t.Setenv("OCMAN_FAKE_AGY_LOAD_ONLY", "0")
	t.Setenv("OCMAN_FAKE_AGY_NO_IMAGES", "0")
	t.Setenv("OCMAN_FAKE_AGY_ALLOCATION", "")
	t.Setenv("OCMAN_FAKE_AGY_MODELS_ERROR", "0")
	t.Setenv("OCMAN_FAKE_EXE", os.Args[0])
	t.Setenv("OCMAN_FAKE_CONFIG", filepath.Dir(opts.Root))
	if err := os.WriteFile(opts.CLI, []byte(`#!/bin/sh
if [ "$#" = 1 ] && [ "$1" = models ]; then
  [ "$OCMAN_FAKE_AGY_MODELS_ERROR" = 1 ] && exit 1
  printf 'gemini-4-neon-high             Gemini 4 Neon (High)\nclaude-sonnet-5-5-medium       Claude Sonnet 5.5 (Medium)\n'
  exit 0
fi
[ "$#" = 5 ] && [ "$1" = acp ] && [ "$2" = --gemini-dir ] && [ "$3" = "$OCMAN_FAKE_CONFIG" ] && [ "$4" = --app-data-dir ] && [ "$5" = managed ] || exit 3
exec "$OCMAN_FAKE_EXE" -test.run '^TestFakeAgent$'
`), 0700); err != nil {
		t.Fatal(err)
	}
}

func TestExecutionPermissionsResumeAndAbort(t *testing.T) {
	opts := testOptions(t)
	opts.MCP = acpexec.MCPConfig{Platform: platformID, MCPAddr: "127.0.0.1:42", MCPTokenFile: mcpauth.TokenPath(t.TempDir())}
	if err := mcpauth.WritePrivateFile(opts.MCP.MCPTokenFile, []byte("test-token")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("OCMAN_FAKE_CHECK_MCP", "1")
	installFakeAgent(t, opts)
	dir := opts.Dir
	path := "/sessions/" + fakeID
	func() {
		b, stop := testBackend(t, opts)
		defer stop()
		var hello providerprotocol.Hello
		call(t, b, http.MethodGet, "/hello", "", 200, &hello)
		if hello.PlatformID != platformID || hello.CLIVersion != opts.Version || !hello.Capabilities.Replay {
			t.Fatalf("hello = %+v", hello)
		}
		call(t, b, http.MethodPost, "/sessions/"+foreignID+"/send", `{"Message":"forbidden"}`, 404, nil)
		var created platforms.CreateSessionResponse
		call(t, b, http.MethodPost, "/sessions", `{"creation":{"sessionId":"draft"}}`, 200, &created)
		if created.ID != fakeID {
			t.Fatalf("created %+v", created)
		}
		if yes, err := ManagedSession(opts.StateDir, opts.Root, fakeID); err != nil || !yes {
			t.Fatalf("binding: %v, %v", yes, err)
		}
		if yes, err := ManagedSession(opts.StateDir, opts.Root, foreignID); err != nil || yes {
			t.Fatalf("foreign binding: %v, %v", yes, err)
		}
		call(t, b, http.MethodPost, path+"/send", `{"Message":"ask"}`, 204, nil)
		permission := waitPrompt(t, b, false)
		id := permission["id"].(string)
		if got := permission["patterns"].([]string)[0]; got != `echo \*` {
			t.Fatalf("permission pattern = %q", got)
		}
		waitChunks(t, b)
		var snapshot providerprotocol.Snapshot
		call(t, b, http.MethodGet, path+"/snapshot", "", 200, &snapshot)
		data, _ := json.Marshal(snapshot)
		if !strings.Contains(string(data), "first second") || !strings.Contains(string(data), "permission.asked") {
			t.Fatalf("snapshot = %s", data)
		}
		call(t, b, http.MethodPost, path+"/send", `{"Message":"overlap"}`, 409, nil)
		call(t, b, http.MethodPost, "/permissions/"+id+"/reply", `{"Reply":"always"}`, 204, nil)
		question := waitPrompt(t, b, true)
		id = question["id"].(string)
		call(t, b, http.MethodPost, "/questions/"+id+"/reply", `{"Answers":[["maybe"]]}`, 400, nil)
		call(t, b, http.MethodPost, "/questions/"+id+"/reply", `{"Answers":[["true"]]}`, 204, nil)
		waitStatus(t, b, db.StatusDone)
		call(t, b, http.MethodGet, path+"/snapshot", "", 200, &snapshot)
		call(t, b, http.MethodPost, path+"/ack", fmt.Sprintf(`{"sequence":%d}`, snapshot.Cursor), 409, nil)
	}()
	opts.Spool = filepath.Join(dir, "replacement-spool")
	b, stop := testBackend(t, opts)
	defer stop()
	other := opts
	other.Spool = filepath.Join(dir, "third-spool")
	if _, lock, err := open(t.Context(), other); err == nil {
		_ = lock.Close()
		t.Fatal("second supervisor acquired the durable root's writer lock")
	}
	t.Setenv("OCMAN_FAKE_AGY_LOAD_ONLY", "1")
	call(t, b, http.MethodPost, path+"/send", `{"Message":"do not fall back"}`, 501, nil)
	t.Setenv("OCMAN_FAKE_AGY_LOAD_ONLY", "0")
	call(t, b, http.MethodPost, path+"/send", `{"Message":"abort"}`, 204, nil)
	waitChunks(t, b)
	call(t, b, http.MethodPost, path+"/abort", `{}`, 204, nil)
	waitStatus(t, b, db.StatusInterrupted)
	if _, err := os.Stat(filepath.Join(dir, "resumed")); err != nil {
		t.Fatal(err)
	}
}

func waitChunks(t *testing.T, b *backend) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		snapshot, _ := b.snapshot(t.Context(), fakeID)
		data, _ := json.Marshal(snapshot)
		if strings.Contains(string(data), "first second") {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("turn emitted no chunks")
}

func call(t *testing.T, b *backend, method, path, body string, status int, out any) {
	t.Helper()
	w := httptest.NewRecorder()
	b.serveHTTP(w, httptest.NewRequestWithContext(t.Context(), method, path, strings.NewReader(body)))
	if w.Code != status {
		t.Fatalf("%s %s: got %d want %d: %s", method, path, w.Code, status, w.Body)
	}
	if out != nil {
		data, _ := io.ReadAll(w.Body)
		if err := json.Unmarshal(data, out); err != nil {
			t.Fatal(err)
		}
	}
}

func waitPrompt(t *testing.T, b *backend, question bool) platforms.LivePrompt {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if prompts := b.pending(fakeID, question); len(prompts) == 1 {
			return prompts[0]
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("no prompt received (question=%v, status=%s)", question, b.lifecycle(b.get(fakeID)).Status)
	return nil
}

func waitStatus(t *testing.T, b *backend, status db.SessionStatus) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if got := b.lifecycle(b.get(fakeID)).Status; got == status {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("status %s, expected %s", b.lifecycle(b.get(fakeID)).Status, status)
}
