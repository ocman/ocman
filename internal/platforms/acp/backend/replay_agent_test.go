package acpbackend

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	acp "github.com/coder/acp-go-sdk"
	"github.com/ocman/ocman/internal/platforms"
	acpexec "github.com/ocman/ocman/internal/platforms/acp"
)

const replayTool = "call-1\nfc-1"

// replayLimit was recorded from Grok 2.0.31 when a usage limit refused a prompt.
const replayLimit = `{"message":"Weekly usage limit reached. It resets in 7 days.: Upgrade your plan for more weekly usage.","failure":"usage_pricing_required"}`

// TestFakeReplayAgent acts as an agent that lets one process hold a session and
// replays stored messages in the shapes Grok 2.0.31 was recorded with. A process
// that ends without session/close leaves the session locked.
func TestFakeReplayAgent(t *testing.T) {
	if os.Getenv("OCMAN_FAKE_REPLAY") != "1" {
		return
	}
	var c *acp.Connection
	ready := make(chan struct{})
	cancelTurn := make(chan struct{}, 1)
	signedIn, open := false, false
	pid := strconv.Itoa(os.Getpid())
	update := func(ctx context.Context, meta map[string]any, raw string) {
		_ = c.SendNotification(ctx, "session/update", map[string]any{"sessionId": fakeID, "_meta": meta, "update": json.RawMessage(raw)})
	}
	appendLine := func(file, line string) {
		f, err := os.OpenFile(file, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
		if err != nil {
			panic(err)
		}
		defer f.Close()
		_, _ = f.WriteString(line + "\n")
	}
	store := func(raw ...string) { appendLine("stored.jsonl", strings.Join(raw, "\n")) }
	chunk := func(kind, text string) string {
		data, _ := json.Marshal(map[string]any{"sessionUpdate": kind, "content": map[string]string{"type": "text", "text": text}})
		return string(data)
	}
	hold := func() *acp.RequestError {
		if !signedIn {
			return acp.NewAuthRequired(nil)
		}
		if held, err := os.ReadFile("lock"); err == nil && string(held) != pid {
			return acp.NewInvalidRequest(map[string]string{"code": "held_by_other_process"})
		}
		open = true
		_ = os.WriteFile("lock", []byte(pid), 0600)
		return nil
	}
	c = acp.NewConnection(func(ctx context.Context, method string, raw json.RawMessage) (any, *acp.RequestError) {
		<-ready
		switch method {
		case "initialize":
			return json.RawMessage(`{"protocolVersion":1,"agentCapabilities":{"loadSession":true,"promptCapabilities":{"image":true},"sessionCapabilities":{"list":{},"resume":{},"close":{}}},"authMethods":[{"id":"cached_token","name":"cached_token"}]}`), nil
		case "authenticate":
			signedIn = true
			return map[string]any{}, nil
		case "session/new":
			if err := hold(); err != nil {
				return nil, err
			}
			return map[string]string{"sessionId": fakeID}, nil
		case "session/list":
			cwd, _ := os.Getwd()
			if _, err := os.Stat("unlisted"); err == nil {
				return map[string]any{"sessions": []any{}}, nil
			}
			return map[string]any{"sessions": []any{map[string]string{"sessionId": fakeID, "cwd": cwd}}}, nil
		case "session/load":
			if _, err := os.Stat("missing"); err == nil {
				return nil, acp.NewInternalError(map[string]string{"code": "FS_NOT_FOUND"})
			}
			if err := hold(); err != nil {
				return nil, err
			}
			if _, err := os.Stat("load-waits"); err == nil {
				appendLine("waiting", pid)
				for err == nil {
					time.Sleep(5 * time.Millisecond)
					_, err = os.Stat("load-waits")
				}
			}
			var req acp.LoadSessionRequest
			_ = json.Unmarshal(raw, &req)
			if cwd, err := os.Getwd(); err != nil || req.Cwd != cwd {
				return nil, acp.NewInvalidParams(nil)
			}
			servers, _ := json.Marshal(req.McpServers)
			appendLine("load-servers", string(servers))
			data, _ := os.ReadFile("stored.jsonl")
			// A session without messages has nothing that can fail to load.
			if _, err := os.Stat("load-fails"); err == nil && len(data) != 0 {
				return nil, acp.NewInternalError(nil)
			}
			for i, line := range bytes.Split(bytes.TrimSpace(data), []byte("\n")) {
				if len(line) > 0 {
					update(ctx, map[string]any{"isReplay": true, "agentTimestampMs": 1000 + i}, string(line))
				}
			}
			// An agent without message storage for failures shows the last one again.
			if _, err := os.Stat("load-late"); err == nil {
				update(ctx, nil, `{"sessionUpdate":"available_commands_update","availableCommands":[]}`)
				update(ctx, nil, chunk("agent_message_chunk", "earlier failure"))
			}
			return map[string]any{}, nil
		case "session/close":
			if !open {
				return nil, acp.NewInvalidParams(nil)
			}
			if _, err := os.Stat("close-fails"); err == nil {
				return nil, acp.NewInternalError(nil)
			}
			open = false
			_ = os.Remove("lock")
			return map[string]any{}, nil
		case "session/set_config_option":
			var p acp.SetSessionConfigOptionRequest
			if json.Unmarshal(raw, &p) != nil || p.ValueId == nil || !open {
				return nil, acp.NewInvalidParams(nil)
			}
			if string(p.ValueId.Value) == "bad-model" {
				return nil, acp.NewInternalError(nil)
			}
			appendLine("models", string(p.ValueId.Value))
			return acp.SetSessionConfigOptionResponse{}, nil
		case "session/cancel":
			cancelTurn <- struct{}{}
			return nil, nil
		case "session/prompt":
			var p acp.PromptRequest
			if json.Unmarshal(raw, &p) != nil || !open {
				return nil, acp.NewInvalidParams(nil)
			}
			text := ""
			for _, block := range p.Prompt {
				content, _ := json.Marshal(block)
				store(`{"sessionUpdate":"user_message_chunk","content":` + string(content) + `,"_meta":{"messageId":"prompt"}}`)
				if block.Text != nil {
					text = block.Text.Text
				}
			}
			switch text {
			case "stopped", "stopped silently":
				if text == "stopped" {
					update(ctx, nil, chunk("agent_message_chunk", "the model refused"))
				}
				return map[string]string{"stopReason": "cancelled"}, nil
			case "limit forgotten":
				_ = os.Remove("stored.jsonl")
				fallthrough
			case "limit":
				return nil, &acp.RequestError{Code: -32003, Message: "Rate limited", Data: json.RawMessage(replayLimit)}
			}
			live := map[string]any{"promptId": "prompt"}
			for _, part := range []string{"Let ", "me see."} {
				update(ctx, live, chunk("agent_thought_chunk", part))
			}
			for _, part := range []string{"first ", "second"} {
				update(ctx, live, chunk("agent_message_chunk", part))
			}
			switch text {
			case "crash forgotten":
				_ = os.Remove("stored.jsonl")
				fallthrough
			case "crash unanswered":
				os.Exit(1)
			}
			store(chunk("agent_thought_chunk", "Let me see."), chunk("agent_message_chunk", "first second"))
			switch text {
			case "tools":
				call, _ := json.Marshal(replayTool)
				id := `"toolCallId":` + string(call)
				update(ctx, live, `{"sessionUpdate":"tool_call",`+id+`,"title":"run_terminal_command","rawInput":{"command":"echo hi"}}`)
				update(ctx, live, `{"sessionUpdate":"tool_call_update",`+id+`,"kind":"execute","title":"Execute echo hi","status":"in_progress"}`)
				done := `,"title":"Execute echo hi","kind":"execute","status":"completed","content":[{"type":"content","content":{"type":"text","text":"hi\n"}}],"rawInput":{"command":"echo hi"}}`
				update(ctx, live, `{"sessionUpdate":"tool_call_update",`+id+done)
				update(ctx, live, chunk("agent_thought_chunk", " "))
				update(ctx, live, chunk("agent_thought_chunk", "Done."))
				update(ctx, live, chunk("agent_message_chunk", "third"))
				if _, err := os.Stat("wait"); err == nil {
					<-cancelTurn
				}
				store(`{"sessionUpdate":"tool_call",`+id+done, chunk("agent_thought_chunk", " Done."), chunk("agent_message_chunk", "third"))
			case "abort":
				<-cancelTurn
				return map[string]string{"stopReason": "cancelled"}, nil
			case "forget":
				_ = os.Remove("stored.jsonl")
			case "crash":
				os.Exit(1)
			case "permission for a known call":
				update(ctx, live, `{"sessionUpdate":"tool_call","toolCallId":"call-3","title":"Copy","kind":"execute","rawInput":{"command":"cp a b"}}`)
				if _, err := acp.SendRequest[acp.RequestPermissionResponse](c, ctx, "session/request_permission", json.RawMessage(`{"sessionId":"`+fakeID+
					`","toolCall":{"toolCallId":"call-3","title":"cp a b"},"options":[{"optionId":"allow-once","name":"Yes","kind":"allow_once"},{"optionId":"reject-once","name":"No","kind":"reject_once"}]}`)); err != nil {
					return nil, acp.NewInternalError(nil)
				}
				return map[string]string{"stopReason": "cancelled"}, nil
			case "permission":
				answer, err := acp.SendRequest[acp.RequestPermissionResponse](c, ctx, "session/request_permission", json.RawMessage(`{"sessionId":"`+fakeID+
					`","toolCall":{"toolCallId":"call-2","kind":"execute","title":"Execute cp","rawInput":{"command":"cp a b"}},"options":[{"optionId":"always-allow","name":"Always","kind":"allow_always"},{"optionId":"allow-once","name":"Yes","kind":"allow_once"},{"optionId":"reject-once","name":"No","kind":"reject_once"}]}`))
				if err != nil || answer.Outcome.Selected == nil {
					return nil, acp.NewInternalError(nil)
				}
				if answer.Outcome.Selected.OptionId == "reject-once" {
					return map[string]string{"stopReason": "cancelled"}, nil
				}
			}
			return map[string]string{"stopReason": "end_turn"}, nil
		}
		return nil, acp.NewMethodNotFound(method)
	}, os.Stdout, os.Stdin)
	close(ready)
	<-c.Done()
	os.Exit(0) // no Go test output on the protocol pipe
}

// anyModel accepts every model without asking the agent.
type anyModel struct{}

func (anyModel) DirectoryCatalog(context.Context, string) (*platforms.DirectoryCatalog, error) {
	return &platforms.DirectoryCatalog{}, nil
}
func (anyModel) ResolveModel(_ context.Context, _, model, _ string) (string, error) {
	return acpexec.NormalizeModel(model), nil
}

func replayAgent() Agent {
	refused := func(code string) func(error) bool {
		return func(err error) bool {
			var rpc *acp.RequestError
			return errors.As(err, &rpc) && strings.Contains(string(rpc.Data), code)
		}
	}
	return Agent{ID: "replayer", Name: "Replayer", LivePrefix: "replay-live-", Catalog: anyModel{},
		Command: func(o Options) acpexec.Command {
			return acpexec.Command{Executable: o.CLI, Args: []string{"-test.run", "^TestFakeReplayAgent$"}}
		},
		Env: func(Options) []string { return append(os.Environ(), "OCMAN_FAKE_REPLAY=1") },
		Prepare: func(ctx context.Context, c *acpexec.Client) error {
			_, err := c.Authenticate(ctx, acp.AuthenticateRequest{MethodId: "cached_token"})
			return err
		},
		Replay: &Replay{Origin: replayOrigin, Busy: refused("held_by_other_process"), Missing: refused("FS_NOT_FOUND")},
	}
}

func replayOrigin(p acp.SessionNotification) (string, int64) {
	id, at := "", int64(0)
	if u := p.Update.UserMessageChunk; u != nil {
		_ = json.Unmarshal(u.Meta["messageId"], &id)
	}
	_ = json.Unmarshal(p.Meta["agentTimestampMs"], &at)
	return id, at
}

func replayOptions(t *testing.T) Options {
	t.Helper()
	// The agent reports its directory without symlinks.
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(dir, "home")
	if err := os.Mkdir(home, 0700); err != nil {
		t.Fatal(err)
	}
	return Options{Agent: replayAgent(), CLI: os.Args[0], Root: home, Dir: dir,
		Spool: filepath.Join(dir, "spool"), StateDir: filepath.Join(dir, "state"), Version: "fake-v1"}
}
