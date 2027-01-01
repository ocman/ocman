package copilot

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	acp "github.com/coder/acp-go-sdk"
	"github.com/google/uuid"
	"github.com/ocman/ocman/internal/testutil"
)

func TestMain(m *testing.M) {
	restore := testutil.IsolateHost()
	code := m.Run()
	restore()
	os.Exit(code)
}

// event is one line of a record, in the shape Copilot 1.0.129 writes.
func event(kind, id string, at time.Time, data any) string {
	line, err := json.Marshal(map[string]any{"type": kind, "id": id, "parentId": nil, "data": data,
		"timestamp": at.UTC().Format("2006-01-02T15:04:05.000Z")})
	if err != nil {
		panic(err)
	}
	return string(line)
}

func appendTo(path string, lines ...string) {
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		panic(err)
	}
	defer f.Close()
	if _, err := f.WriteString(strings.Join(lines, "\n") + "\n"); err != nil {
		panic(err)
	}
}

// hold marks a session open as a Copilot process does, until release.
func hold(dir string) (release func()) {
	base := filepath.Join(dir, "inuse."+strconv.Itoa(os.Getpid()))
	f, err := os.Create(base + ".hold")
	if err == nil {
		err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX)
	}
	if err == nil {
		err = os.WriteFile(base+".lock", nil, 0o600)
	}
	if err != nil {
		panic(err)
	}
	return func() {
		_ = os.Remove(base + ".lock")
		_ = os.Remove(base + ".hold")
		_ = f.Close()
	}
}

// fakeAgent answers like Copilot 1.0.129. It is a disposable stdio peer, never
// a real installed agent, and writes only to the COPILOT_HOME of the test.
type fakeAgent struct {
	c       *acp.Connection
	home    string
	id, dir string
	release func() // the open session's mark, or nil
	model   string
	cancel  chan struct{}
	steps   int
}

// TestCopilotAgentProcess is the fake agent's process.
func TestCopilotAgentProcess(t *testing.T) {
	if os.Getenv("OCMAN_COPILOT_TEST_PROCESS") != "1" {
		return
	}
	a := &fakeAgent{home: os.Getenv("COPILOT_HOME"), model: "auto", cancel: make(chan struct{}, 1)}
	ready := make(chan struct{})
	a.c = acp.NewConnection(func(ctx context.Context, method string, raw json.RawMessage) (any, *acp.RequestError) {
		<-ready
		return a.handle(ctx, method, raw)
	}, os.Stdout, os.Stdin)
	close(ready)
	<-a.c.Done()
	os.Exit(0) // no Go test output on the protocol pipe
}

func (a *fakeAgent) options() []any {
	choice := func(v, name string, meta any) map[string]any {
		return map[string]any{"value": v, "name": name, "description": name, "_meta": meta}
	}
	options := []any{map[string]any{"type": "select", "id": "model", "name": "Model", "currentValue": a.model, "options": []any{
		map[string]any{"value": "auto", "name": "Auto", "description": "Let Copilot pick the best model", "_meta": nil},
		choice("gpt-5.6", "GPT-5.6", map[string]string{"copilotUsage": "1x", "copilotEnablement": "enabled"}),
		choice("off", "Off", map[string]string{"copilotEnablement": "disabled"}),
		choice("Loc/own", "Loc/own", map[string]string{"copilotEnablement": "enabled"}),
	}}}
	if a.model == "gpt-5.6" {
		options = append(options, map[string]any{"type": "select", "id": "reasoning_effort", "name": "Reasoning Effort", "currentValue": "medium",
			"options": []any{choice("low", "low", nil), choice("high", "high", nil)}})
	}
	return options
}

func (a *fakeAgent) open(id string) {
	a.id, a.dir = id, sessionDir(a.home, id)
	if err := os.MkdirAll(a.dir, 0o700); err != nil {
		panic(err)
	}
	a.release = hold(a.dir)
}

func (a *fakeAgent) handle(ctx context.Context, method string, raw json.RawMessage) (any, *acp.RequestError) {
	appendTo(filepath.Join(a.home, "calls"), method+" "+string(raw))
	if _, err := os.Stat(filepath.Join(a.home, "signed-out")); err == nil && (method == "session/new" || method == "session/load") {
		return nil, acp.NewAuthRequired(nil)
	}
	switch method {
	case "initialize":
		version := "1.0.129"
		if data, err := os.ReadFile(filepath.Join(a.home, "version")); err == nil {
			version = string(data)
		}
		return json.RawMessage(`{"protocolVersion":1,"agentInfo":{"name":"Copilot","title":"Copilot","version":"` + version + `"},"agentCapabilities":{"loadSession":true,"promptCapabilities":{"image":true,"embeddedContext":true},"mcpCapabilities":{"http":true,"sse":true},"sessionCapabilities":{"list":{},"close":{}}},"authMethods":[{"type":"terminal","id":"copilot-login","name":"Log in with Copilot CLI","args":["login"]}]}`), nil
	case "session/new":
		var req acp.NewSessionRequest
		_ = json.Unmarshal(raw, &req)
		a.open(uuid.NewString())
		_ = os.WriteFile(filepath.Join(a.dir, "workspace.yaml"), fmt.Appendf(nil, "id: %s\ncwd: %s\n", a.id, req.Cwd), 0o600)
		return map[string]any{"sessionId": a.id, "configOptions": a.options()}, nil
	case "session/load":
		var req acp.LoadSessionRequest
		_ = json.Unmarshal(raw, &req)
		if _, err := os.Stat(filepath.Join(sessionDir(a.home, string(req.SessionId)), eventsFile)); err != nil {
			return nil, &acp.RequestError{Code: codeSessionNotFound, Message: "Resource not found: Session not found"}
		}
		a.open(string(req.SessionId))
		if _, err := os.Stat(filepath.Join(a.home, "intruder")); err == nil { // another Copilot opens it too
			_ = os.WriteFile(filepath.Join(a.dir, "inuse.1.lock"), nil, 0o600)
		}
		// The replay leaves out times, images and reasoning, so nothing may use it.
		a.update(ctx, `{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"replayed"}}`)
		return map[string]any{"configOptions": a.options()}, nil
	case "session/close":
		if a.release == nil {
			return nil, acp.NewInvalidParams(nil)
		}
		a.release()
		a.release = nil
		return map[string]any{}, nil
	case "session/set_config_option":
		var p acp.SetSessionConfigOptionRequest
		if json.Unmarshal(raw, &p) != nil || p.ValueId == nil || p.ValueId.Value == "unknown" {
			return nil, acp.NewInvalidParams(nil)
		}
		if _, err := os.Stat(filepath.Join(a.home, "late-intruder")); err == nil {
			_ = os.WriteFile(filepath.Join(a.dir, "inuse.1.lock"), nil, 0o600)
		}
		if p.ValueId.ConfigId == "model" {
			a.model = string(p.ValueId.Value)
		}
		return map[string]any{"configOptions": a.options()}, nil
	case "session/cancel":
		a.cancel <- struct{}{}
		return nil, nil
	case "session/prompt":
		return a.prompt(ctx, raw)
	}
	return nil, acp.NewMethodNotFound(method)
}

func (a *fakeAgent) update(ctx context.Context, raw string) {
	_ = a.c.SendNotification(ctx, "session/update", map[string]any{"sessionId": a.id, "update": json.RawMessage(raw)})
}

func (a *fakeAgent) store(kind string, data any) {
	path := filepath.Join(a.dir, eventsFile)
	if _, err := os.Stat(path); err != nil {
		appendTo(path, event("session.start", uuid.NewString(), time.Now(), map[string]any{"sessionId": a.id}))
	}
	appendTo(path, event(kind, uuid.NewString(), time.Now(), data))
}

// say streams and stores one model answer, whose reasoning and text have
// different live message IDs.
func (a *fakeAgent) say(ctx context.Context, thought, text string) {
	a.steps++
	if thought != "" {
		a.update(ctx, fmt.Sprintf(`{"sessionUpdate":"agent_thought_chunk","messageId":"thought-%d","content":{"type":"text","text":%q}}`, a.steps, thought))
	}
	for _, part := range strings.SplitAfter(text, " ") {
		a.update(ctx, fmt.Sprintf(`{"sessionUpdate":"agent_message_chunk","messageId":"answer-%d","content":{"type":"text","text":%q}}`, a.steps, part))
	}
	a.store("assistant.message", map[string]any{"messageId": fmt.Sprintf("answer-%d", a.steps), "model": "gpt-5.6", "content": text, "reasoningText": thought, "toolRequests": []any{}})
}

func (a *fakeAgent) prompt(ctx context.Context, raw json.RawMessage) (any, *acp.RequestError) {
	var p acp.PromptRequest
	if json.Unmarshal(raw, &p) != nil || a.release == nil {
		return nil, acp.NewInvalidParams(nil)
	}
	text, attachments := "", []any{}
	for _, block := range p.Prompt {
		if block.Text != nil {
			text = block.Text.Text
		}
		if block.Image != nil {
			a.store("session.binary_asset", map[string]any{"assetId": "sha256:1", "type": "image", "mimeType": block.Image.MimeType, "data": block.Image.Data})
			attachments = append(attachments, map[string]any{"type": "file", "path": "/work/acp-resource.png", "assetId": "sha256:1", "mimeType": block.Image.MimeType})
		}
	}
	end := map[string]string{"stopReason": "end_turn"}
	if text == "/usage" { // answered by the CLI itself, without a record
		a.update(ctx, `{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"Usage: 0"}}`)
		return end, nil
	}
	if rest, ok := strings.CutPrefix(text, "/session delete "); ok {
		id, yes := strings.CutSuffix(rest, " --yes")
		if _, err := os.Stat(filepath.Join(a.home, "keep")); err != nil && yes && id != a.id {
			_ = os.RemoveAll(sessionDir(a.home, id))
		}
		return end, nil
	}
	a.store("user.message", map[string]any{"content": text, "messageId": uuid.NewString(), "attachments": attachments})
	switch text {
	case "fail":
		a.update(ctx, `{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"Error: You have no quota"}}`)
		a.store("session.error", map[string]any{"errorType": "quota", "message": "You have no quota left."})
		return end, nil
	case "wait":
		a.update(ctx, `{"sessionUpdate":"agent_message_chunk","messageId":"lost","content":{"type":"text","text":"half an ans"}}`)
		<-a.cancel
		a.store("abort", map[string]string{"reason": "user_initiated"})
		return map[string]string{"stopReason": "cancelled"}, nil
	case "tools":
		return a.tools(ctx)
	}
	a.say(ctx, "Let me see.", "Hello world")
	return end, nil
}

// tools runs a command after asking, next to a subagent.
func (a *fakeAgent) tools(ctx context.Context) (any, *acp.RequestError) {
	const call = `"toolCallId":"call-1","title":"touch a","kind":"execute","status":"pending","rawInput":{"command":"touch a","description":"Touch"}`
	a.say(ctx, "", "Let me run it.")
	a.update(ctx, `{"sessionUpdate":"tool_call",`+call+`}`)
	a.update(ctx, `{"sessionUpdate":"agent_message_chunk","messageId":"sub","content":{"type":"text","text":"subagent text"},"_meta":{"github.com/copilot":{"agentId":"sub-1"}}}`)
	a.update(ctx, `{"sessionUpdate":"tool_call","toolCallId":"call-sub","title":"subagent tool","kind":"execute","_meta":{"github.com/copilot":{"agentId":"sub-1"}}}`)
	a.store("tool.execution_start", map[string]any{"toolCallId": "call-1", "toolName": "bash", "toolTitle": "Running command", "arguments": map[string]string{"command": "touch a"}})
	answer, err := acp.SendRequest[acp.RequestPermissionResponse](a.c, ctx, "session/request_permission", json.RawMessage(
		`{"sessionId":"`+a.id+`","toolCall":{`+call+`},"options":[{"optionId":"allow_once","kind":"allow_once","name":"Allow once"},{"optionId":"allow_always","kind":"allow_always","name":"Always allow"},{"optionId":"reject_once","kind":"reject_once","name":"Deny"}]}`))
	if err != nil || answer.Outcome.Selected == nil {
		return nil, acp.NewInternalError(nil)
	}
	if answer.Outcome.Selected.OptionId != "allow_once" {
		a.store("tool.execution_complete", map[string]any{"toolCallId": "call-1", "success": false, "error": map[string]string{"message": "The user rejected this tool call.", "code": "rejected"}})
		return map[string]string{"stopReason": "end_turn"}, nil
	}
	a.update(ctx, `{"sessionUpdate":"tool_call_update","toolCallId":"call-1","status":"completed","content":[{"type":"content","content":{"type":"text","text":"done"}}]}`)
	a.store("tool.execution_complete", map[string]any{"toolCallId": "call-1", "success": true, "result": map[string]string{"content": "done"}})
	a.say(ctx, "", "All done.")
	return map[string]string{"stopReason": "end_turn"}, nil
}
