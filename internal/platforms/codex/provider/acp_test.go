package codexprovider

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	acp "github.com/coder/acp-go-sdk"
	"github.com/ocman/ocman/internal/platforms"
	acpexec "github.com/ocman/ocman/internal/platforms/acp"
	"github.com/ocman/ocman/internal/platforms/codex/acptest"
	codexappserver "github.com/ocman/ocman/internal/platforms/codex/appserver"
	"github.com/ocman/ocman/internal/platforms/codex/appserver/codextest"
)

func acpHarness(t *testing.T) (*harness, string) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "state.json")
	t.Setenv("FAKE_CODEX", "1")
	t.Setenv("FAKE_CODEX_ACP_STATE", path)
	h := newHarness(t, func(s *codextest.Server) {
		scripted(s)
		acptest.ConfigureNative(s, path)
	}, Options{CLI: exe, ACPCommand: acpexec.Command{Executable: exe}, Home: t.TempDir(), MCP: acpexec.MCPConfig{Platform: PlatformID, MCPAddr: "127.0.0.1:42"}})
	return h, path
}

func createACP(t *testing.T, h *harness) {
	t.Helper()
	var session platforms.CreateSessionResponse
	if code := h.call("POST", "/sessions", platforms.CreateSessionRequest{Directory: "/repo", Title: "Test"}, &session); code != http.StatusOK || session.ID != "thr" {
		t.Fatalf("create = %d %+v", code, session)
	}
}

func sendACP(t *testing.T, h *harness, req platforms.SendMessageRequest) {
	t.Helper()
	var response any
	if code := h.call("POST", "/sessions/thr/send", req, &response); code != http.StatusNoContent {
		t.Fatalf("send = %d %+v", code, response)
	}
}

func TestACPPluginRootKeepsTitleWhileFirstTurnIsRunning(t *testing.T) {
	t.Run("first write succeeds", func(t *testing.T) { checkACPPluginRootTitle(t, 0) })
	t.Run("first write fails", func(t *testing.T) { checkACPPluginRootTitle(t, 1) })
	t.Run("both writes fail", func(t *testing.T) { checkACPPluginRootTitle(t, 2) })
}

func checkACPPluginRootTitle(t *testing.T, failedWrites int32) {
	t.Helper()
	t.Setenv("FAKE_CODEX_ACP_HANG", "1")
	t.Setenv("FAKE_CODEX_APPROVAL", "1")
	t.Setenv("FAKE_CODEX_ACP_HOLD_FIRST_UPDATE", "1")
	h, _ := acpHarness(t)
	if _, _, err := h.b.conn(t.Context()); err != nil {
		t.Fatal(err)
	}
	var name atomic.Pointer[string]
	var writes atomic.Int32
	firstWrite := make(chan struct{})
	h.fake().Handle(codexappserver.MethodThreadRead, func(json.RawMessage) (any, error) {
		thread := codexappserver.Thread{ID: "thr", Cwd: "/repo", Preview: "Static pull request code review"}
		if n := name.Load(); n != nil {
			thread.Name = *n
		}
		return map[string]any{"thread": thread}, nil
	})
	h.fake().Handle(codexappserver.MethodThreadNameSet, func(raw json.RawMessage) (any, error) {
		var req codexappserver.ThreadNameSetParams
		if err := json.Unmarshal(raw, &req); err != nil {
			return nil, err
		}
		if req.ThreadID != "thr" {
			return nil, errors.New("wrong root thread")
		}
		attempt := writes.Add(1)
		if attempt == 1 {
			defer close(firstWrite)
		}
		if attempt <= failedWrites {
			return nil, errors.New("thread not ready for rename")
		}
		name.Store(&req.Name)
		return map[string]any{}, nil
	})
	const title = "plugin:be.nousefreak.prreview:review:ocman/ocman:42:1:abcdef"
	if code := h.call("POST", "/sessions", platforms.CreateSessionRequest{Directory: "/repo", Title: title}, nil); code != http.StatusOK {
		t.Fatalf("create = %d", code)
	}
	sendACP(t, h, platforms.SendMessageRequest{Message: "Static pull request code review"})
	permission := h.next("permission.asked", nil)
	select {
	case <-firstWrite:
	case <-time.After(2 * time.Second):
		t.Fatal("root title write waited for the first assistant update")
	}
	assertTitle := func() {
		t.Helper()
		snap, err := h.b.history(t.Context(), "thr")
		if err != nil {
			t.Fatal(err)
		}
		if got := snap.Session.Title; got != title {
			t.Fatalf("review root title = %q, want %q", got, title)
		}
	}
	if failedWrites == 0 {
		assertTitle()
	}
	if code := h.call("POST", "/permissions/"+permission["id"].(string)+"/reply", platforms.RespondPermissionRequest{Reply: "once"}, nil); code != http.StatusNoContent {
		t.Fatalf("reply = %d", code)
	}
	h.next("message.part.updated", func(p map[string]any) bool { return part(p)["id"] == "prt_a1" })
	if code := h.call("POST", "/sessions/thr/abort", nil, nil); code != http.StatusNoContent {
		t.Fatalf("abort = %d", code)
	}
	if failedWrites == 2 {
		h.next("message.updated", func(p map[string]any) bool {
			failure, _ := info(p)["error"].(map[string]any)
			data, _ := failure["data"].(map[string]any)
			message, _ := data["message"].(string)
			return strings.Contains(message, "persisting Codex session title")
		})
	}
	h.next("session.idle", nil)
	if failedWrites < 2 {
		assertTitle()
	}
	wantWrites := min(failedWrites+1, 2)
	if got := writes.Load(); got != wantWrites {
		t.Fatalf("title writes = %d, want %d", got, wantWrites)
	}
}

func TestACPExecutionKeepsNativeIdentities(t *testing.T) {
	h, path := acpHarness(t)
	createACP(t, h)
	sendACP(t, h, platforms.SendMessageRequest{Message: "hi"})
	user := h.next("message.updated", func(p map[string]any) bool { return info(p)["role"] == "user" })
	if info(user)["id"] != "msg_u1" {
		t.Fatalf("user identity = %+v", user)
	}
	first := h.next("message.updated", func(p map[string]any) bool { return info(p)["role"] == "assistant" })
	if info(first)["id"] != "msg_r1" {
		t.Fatalf("empty native reasoning must own the reply group: %+v", first)
	}
	h.next("message.part.updated", func(p map[string]any) bool { return part(p)["id"] == "prt_a1" && part(p)["text"] == "Hello from ACP" })
	h.next("session.idle", nil)
	if snap, err := h.b.history(t.Context(), "thr"); err != nil || len(snap.Messages) != 2 || snap.Messages[1].ID != "msg_r1" {
		t.Fatalf("native history = %+v %v", snap, err)
	}
	state := acptest.ReadState(path)
	if state.CLI != h.b.opts.CLI || state.Home != h.b.opts.Home {
		t.Fatalf("adapter used a different native source: %+v", state)
	}
	if !slices.Contains(state.Calls, "session/new") || !slices.Contains(state.Calls, "session/prompt") {
		t.Fatal(state.Calls)
	}
	for _, call := range h.fake().Calls() {
		if slices.Contains([]string{"thread/resume", "thread/start", "turn/start"}, call.Method) {
			t.Fatalf("native reader became an execution owner: %s", call.Method)
		}
	}
	// Another prompt uses the same ACP session and gets new canonical IDs.
	sendACP(t, h, platforms.SendMessageRequest{Message: "again", Model: "openai/gpt-test", Reasoning: "high"})
	h.next("session.idle", nil)
	state = acptest.ReadState(path)
	if len(state.Turns) != 2 || slices.Contains(state.Calls, "session/resume") || strings.Count(strings.Join(state.Calls, ","), "session/set_config_option") != 2 {
		t.Fatal(state.Calls)
	}
}

func TestACPPermissionResolutionIsDurable(t *testing.T) {
	t.Setenv("FAKE_CODEX_APPROVAL", "1")
	h, _ := acpHarness(t)
	createACP(t, h)
	sendACP(t, h, platforms.SendMessageRequest{Message: "hi"})
	request := h.next("permission.asked", nil)
	if request["permission"] != "bash" {
		t.Fatal(request)
	}
	id := request["id"].(string)
	if code := h.call("POST", "/permissions/"+id+"/reply", platforms.RespondPermissionRequest{Reply: "always"}, nil); code != http.StatusNoContent {
		t.Fatal(code)
	}
	h.next("permission.replied", nil)
	h.next("session.idle", nil)
	var pending []map[string]any
	h.call("GET", "/permissions?sessionID=thr", nil, &pending)
	if len(pending) != 0 {
		t.Fatal(pending)
	}
}

func TestACPQuestionsRetainSessionAndToolScope(t *testing.T) {
	t.Setenv("FAKE_CODEX_ACP_QUESTION", "1")
	h, _ := acpHarness(t)
	createACP(t, h)
	sendACP(t, h, platforms.SendMessageRequest{Message: "hi"})
	request := h.next("question.asked", nil)
	if request["sessionID"] != "thr" || request["tool"].(map[string]any)["callID"] != "question-tool" {
		t.Fatal(request)
	}
	id := request["id"].(string)
	if code := h.call("POST", "/questions/"+id+"/reply", platforms.RespondQuestionRequest{Answers: [][]string{{"A"}}}, nil); code != http.StatusNoContent {
		t.Fatal(code)
	}
	h.next("question.replied", nil)
	h.next("session.idle", nil)
}

func TestACPCancellationSteeringAndNativeReaderFailure(t *testing.T) {
	t.Setenv("FAKE_CODEX_ACP_HANG", "1")
	h, path := acpHarness(t)
	createACP(t, h)
	sendACP(t, h, platforms.SendMessageRequest{Message: "wait"})
	h.next("message.part.updated", func(p map[string]any) bool { return part(p)["id"] == "prt_a1" })
	// A read-only app-server failure must not release ACP's turn admission.
	h.b.mu.Lock()
	reader := h.b.client
	h.b.mu.Unlock()
	_ = reader.Close()
	h.b.mu.Lock()
	running := h.b.sessions["thr"].running
	h.b.mu.Unlock()
	if !running {
		t.Fatal("native reader failure settled an ACP turn")
	}
	sendACP(t, h, platforms.SendMessageRequest{Message: "steer"})
	if code := h.call("POST", "/sessions/thr/abort", nil, nil); code != http.StatusNoContent {
		t.Fatal(code)
	}
	h.next("session.idle", nil)
	state := acptest.ReadState(path)
	if !slices.Contains(state.Calls, "_session/steering") || !slices.Contains(state.Calls, "session/cancel") {
		t.Fatal(state.Calls)
	}
}

func TestACPDisconnectNeverFallsBack(t *testing.T) {
	t.Setenv("FAKE_CODEX_ACP_EXIT", "1")
	h, path := acpHarness(t)
	createACP(t, h)
	sendACP(t, h, platforms.SendMessageRequest{Message: "hi"})
	h.next("message.updated", func(p map[string]any) bool { return info(p)["error"] != nil })
	h.next("session.idle", nil)
	if count := strings.Count(strings.Join(acptest.ReadState(path).Calls, ","), "session/prompt"); count != 1 {
		t.Fatalf("prompt replayed %d times", count)
	}
	for _, call := range h.fake().Calls() {
		if call.Method == "turn/start" || call.Method == "thread/resume" {
			t.Fatal("native fallback", call.Method)
		}
	}
}

func TestACPUnsupportedControlsAndMissingAdapter(t *testing.T) {
	h, _ := acpHarness(t)
	createACP(t, h)
	if code := h.call("POST", "/sessions/thr/shell", platforms.RunShellRequest{Command: "ls"}, nil); code != http.StatusNotImplemented {
		t.Fatal(code)
	}
	if code := h.call("POST", "/sessions/thr/send", platforms.SendMessageRequest{Message: "!ls"}, nil); code != http.StatusNotImplemented {
		t.Fatal("raw shell became an LLM prompt", code)
	}
	if code := h.call("POST", "/sessions/thr/fork", platforms.ForkSessionRequest{MessageID: "msg_u1"}, nil); code != http.StatusNotImplemented {
		t.Fatal(code)
	}
	if code := h.call("POST", "/sessions", platforms.CreateSessionRequest{Directory: "relative"}, nil); code != http.StatusBadRequest {
		t.Fatal(code)
	}
	if code := h.call("POST", "/sessions/thr/send", platforms.SendMessageRequest{}, nil); code != http.StatusBadRequest {
		t.Fatal(code)
	}
	if code := h.call("POST", "/sessions/thr/send", platforms.SendMessageRequest{Images: []platforms.ImageAttachment{{URL: "https://image"}}}, nil); code != http.StatusBadRequest {
		t.Fatal(code)
	}
	if _, err := acpInput(platforms.SendMessageRequest{Images: []platforms.ImageAttachment{{URL: "data:image/png;base64,AA"}}}); err != nil {
		t.Fatal(err)
	}
	h.b.acp.close()
	h.b.opts.ACPCommand.Executable = filepath.Join(t.TempDir(), "missing")
	_, err := h.b.acp.create(context.Background(), platforms.CreateSessionRequest{Directory: "/repo"})
	if !errors.Is(err, platforms.ErrCreationRejected) || !strings.Contains(err.Error(), "install @agentclientprotocol/codex-acp") {
		t.Fatal(err)
	}
}

func TestACPQuestionSchemasFailClosed(t *testing.T) {
	for _, raw := range []string{
		`{"type":"object","properties":{"x":{"type":"string"}}}`,
		`{"type":"object","properties":{"x":{"type":"boolean"}}}`,
		`{"type":"object","properties":{"x":{"type":"string","enum":["a","b"]}}}`,
	} {
		var schema acp.UnstableElicitationSchema
		if err := json.Unmarshal([]byte(raw), &schema); err != nil {
			t.Fatal(err)
		}
		fields, err := acpexec.ParseElicitationSchema(schema, acpexec.ElicitationParseOptions{RejectCodexSecret: true})
		if err != nil || len(fields) != 1 {
			t.Fatalf("%+v %v", fields, err)
		}
	}
	var secret acp.UnstableElicitationSchema
	if err := json.Unmarshal([]byte(`{"type":"object","properties":{"password":{"type":"string","_meta":{"codex":{"isSecret":true}}}}}`), &secret); err != nil {
		t.Fatal(err)
	}
	if _, err := acpexec.ParseElicitationSchema(secret, acpexec.ElicitationParseOptions{RejectCodexSecret: true}); !errors.Is(err, platforms.ErrUnsupported) {
		t.Fatal(err)
	}
}
