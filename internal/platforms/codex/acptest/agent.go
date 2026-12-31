// Package acptest supplies a disposable ACP peer and its native history for
// tests. It never invokes a real coding agent or opens a platform database.
package acptest

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"

	acp "github.com/coder/acp-go-sdk"
	codexappserver "github.com/ocman/ocman/internal/platforms/codex/appserver"
)

type State struct {
	CLI                string                     `json:"cli"`
	Home               string                     `json:"home"`
	AgentMode          string                     `json:"agentMode"` // INITIAL_AGENT_MODE
	Directory          string                     `json:"directory"`
	CreatedAt          int64                      `json:"createdAt"`
	Revision           int64                      `json:"revision"`
	Turns              []codexappserver.Turn      `json:"turns"`
	Items              []codexappserver.ItemEntry `json:"items"`
	Calls              []string                   `json:"calls"`
	Cancelled          []string                   `json:"cancelled"` // session/cancel targets
	ClientCapabilities map[string]any             `json:"clientCapabilities"`
	// Goal is the thread's /goal, read by the native fake's thread/goal/get.
	Goal *codexappserver.ThreadGoal `json:"goal,omitempty"`
}

func ReadState(path string) State {
	var state State
	data, _ := os.ReadFile(path)
	_ = json.Unmarshal(data, &state)
	return state
}

type Config struct {
	State      string
	Permission bool
	Hang       bool
	Exit       bool
	Question   bool
	MCP        string // MCP approval scenario, see mcpApproval
	Reply      string
}

type agent struct {
	config Config
	conn   *acp.Connection
	mu     sync.Mutex
	state  State
	cancel context.CancelFunc
	host   string // optional fixture for a runtime that keeps its original helper path
}

func Serve(r io.Reader, w io.Writer, config Config) {
	a := &agent{config: config, state: ReadState(config.State)}
	if os.Getenv("FAKE_CODEX_ACP_CHECK_HOST") != "" {
		cli, err := filepath.EvalSymlinks(os.Getenv("CODEX_PATH"))
		if err != nil {
			panic(err)
		}
		a.host = filepath.Join(filepath.Dir(cli), "codex-code-mode-host")
	}
	ready := make(chan struct{})
	a.conn = acp.NewConnection(func(ctx context.Context, method string, raw json.RawMessage) (any, *acp.RequestError) {
		<-ready
		return a.handle(ctx, method, raw)
	}, w, r)
	close(ready)
	<-a.conn.Done()
}

func (a *agent) saveLocked() {
	a.state.Revision++
	data, err := json.Marshal(a.state)
	if err != nil {
		panic(err)
	}
	if err := os.WriteFile(a.config.State+".tmp", data, 0o600); err != nil {
		panic(err)
	}
	if err := os.Rename(a.config.State+".tmp", a.config.State); err != nil {
		panic(err)
	}
}

func (a *agent) handle(ctx context.Context, method string, raw json.RawMessage) (any, *acp.RequestError) {
	a.mu.Lock()
	a.state.Calls = append(a.state.Calls, method)
	a.saveLocked()
	a.mu.Unlock()
	switch method {
	case "initialize":
		var request struct {
			ClientCapabilities map[string]any `json:"clientCapabilities"`
		}
		_ = json.Unmarshal(raw, &request)
		a.mu.Lock()
		a.state.ClientCapabilities = request.ClientCapabilities
		a.state.CLI, a.state.Home = os.Getenv("CODEX_PATH"), os.Getenv("CODEX_HOME")
		a.state.AgentMode = os.Getenv("INITIAL_AGENT_MODE")
		a.saveLocked()
		a.mu.Unlock()
		return map[string]any{"protocolVersion": 1, "agentInfo": map[string]any{"name": "codex-acp-test", "version": "2.18.0"},
			"agentCapabilities": map[string]any{"quota": quotaCapability(), "loadSession": true, "sessionCapabilities": map[string]any{"resume": map[string]any{}, "fork": map[string]any{}}, "mcpCapabilities": map[string]any{"http": true}, "promptCapabilities": map[string]any{"image": true}},
			"authMethods":       []any{}, "_meta": map[string]any{"steering": map[string]any{"supported": true}}}, nil
	case "session/new":
		var request struct {
			Cwd string `json:"cwd"`
		}
		_ = json.Unmarshal(raw, &request)
		a.mu.Lock()
		a.state.Directory = request.Cwd
		a.state.CreatedAt = time.Now().Unix()
		a.saveLocked()
		a.mu.Unlock()
		if path := os.Getenv("FAKE_CODEX_LAUNCHES"); path != "" {
			f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
			if err != nil {
				panic(err)
			}
			_, _ = fmt.Fprintf(f, "%s ACP %s\n", os.Getenv("CODEX_HOME"), raw)
			_ = f.Close()
		}
		_ = a.conn.SendNotification(ctx, "session/update", acp.SessionNotification{SessionId: "thr", Update: acp.SessionUpdate{
			AvailableCommandsUpdate: &acp.SessionAvailableCommandsUpdate{AvailableCommands: []acp.AvailableCommand{
				{Name: "status", Description: "Show Codex status"}, {Name: "compact", Description: "Compact Codex history"},
			}},
		}})
		return map[string]any{"sessionId": "thr"}, nil
	case "session/resume", "session/load", "session/set_config_option", "authenticate":
		if os.Getenv("FAKE_CODEX_OWNERSHIP_CONFLICT") != "" && method == "session/resume" {
			return nil, &acp.RequestError{Code: -32600, Message: "thread thr already has an active writer"}
		}
		if method == "session/resume" && os.Getenv("FAKE_CODEX_ACP_RESUME_CHILD") != "" {
			_ = a.conn.SendNotification(ctx, "session/update", map[string]any{"sessionId": "thr", "update": map[string]any{
				"sessionUpdate": "subagent_update", "sessionId": "thr:subagent:child", "state": map[string]any{"state": "running"},
			}})
		}
		return map[string]any{}, nil
	case "session/fork":
		return map[string]any{"sessionId": "thr-fork"}, nil
	case "quota/status":
		if os.Getenv("FAKE_CODEX_ACP_QUOTA") == "error" {
			return nil, acp.NewInternalError(nil)
		}
		return json.RawMessage(`{"pools":[{"poolId":"codex","meters":[{"meterId":"primary","usedPercent":20,"window":"PT5H"}]},{"poolId":"credits","label":"Credits","meters":[{"meterId":"spend_cap","label":"Monthly spend limit","used":5,"limit":20,"unit":"USD"}]}]}`), nil
	case "_session/steering":
		return map[string]any{"outcome": "injected"}, nil
	case "_session/goal":
		var req struct {
			SessionID string `json:"sessionId"`
			Action    string `json:"action"`
		}
		if json.Unmarshal(raw, &req) != nil || req.SessionID != "thr" {
			return nil, acp.NewInvalidParams(nil)
		}
		a.mu.Lock()
		defer a.mu.Unlock()
		if a.state.Goal == nil {
			return nil, acp.NewInvalidParams(nil)
		}
		// FAKE_CODEX_ACP_GOAL_IGNORED acknowledges a pause that never lands.
		if req.Action == "pause" && os.Getenv("FAKE_CODEX_ACP_GOAL_IGNORED") == "" {
			a.state.Goal.Status = "paused"
			a.saveLocked()
		}
		return map[string]any{}, nil
	case "_test/notify":
		if err := a.conn.SendNotification(ctx, "session/update", raw); err != nil {
			return nil, acp.NewInternalError(nil)
		}
		return map[string]any{}, nil
	case "session/cancel":
		var req acp.CancelNotification
		_ = json.Unmarshal(raw, &req)
		a.mu.Lock()
		a.state.Cancelled = append(a.state.Cancelled, string(req.SessionId))
		a.saveLocked()
		if a.cancel != nil {
			a.cancel()
		}
		a.mu.Unlock()
		return nil, nil
	case "session/prompt":
		var req acp.PromptRequest
		if err := json.Unmarshal(raw, &req); err != nil {
			return nil, acp.NewInvalidParams(nil)
		}
		if a.config.Exit {
			os.Exit(3)
		}
		return a.prompt(ctx, req)
	default:
		return nil, acp.NewMethodNotFound(method)
	}
}

func (a *agent) prompt(ctx context.Context, req acp.PromptRequest) (any, *acp.RequestError) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	a.mu.Lock()
	a.cancel = cancel
	index := len(a.state.Turns) + 1
	id, user, reasoning, reply := fmt.Sprintf("t%d", index), fmt.Sprintf("u%d", index), fmt.Sprintf("r%d", index), fmt.Sprintf("a%d", index)
	ts := time.Now().UnixMilli()
	turn := codexappserver.Turn{ID: id, Status: codexappserver.TurnInProgress, StartedAt: ts / 1000}
	items := []codexappserver.Item{
		{ID: user, Type: "userMessage", Content: []codexappserver.UserInput{{Type: "text", Text: "hello"}}, StartedAtMs: ts},
		{ID: reasoning, Type: "reasoning", Summary: []string{""}, StartedAtMs: ts},
		{ID: reply, Type: "agentMessage", Text: "", StartedAtMs: ts},
	}
	for _, it := range items {
		a.state.Items = append(a.state.Items, codexappserver.ItemEntry{TurnID: id, Item: it, StartedAtMs: ts})
	}
	a.state.Turns = append(a.state.Turns, turn)
	a.saveLocked()
	a.mu.Unlock()
	update := func(text string) {
		u := acp.UpdateAgentMessageText(text)
		u.AgentMessageChunk.MessageId = (*acp.MessageId)(&reply)
		_ = a.conn.SendNotification(ctx, "session/update", acp.SessionNotification{SessionId: req.SessionId, Update: u})
	}
	message := a.config.Reply
	if message == "" {
		message = "Hello from ACP"
	}
	middle := len(message) / 2
	holdFirstUpdate := os.Getenv("FAKE_CODEX_ACP_HOLD_FIRST_UPDATE") != ""
	if !holdFirstUpdate {
		update(message[:middle])
	}
	stop := "end_turn"
	if a.config.Permission {
		result, err := acp.SendRequest[acp.RequestPermissionResponse](a.conn, ctx, "session/request_permission", acp.RequestPermissionRequest{
			SessionId: req.SessionId, ToolCall: acp.ToolCallUpdate{ToolCallId: "command", Kind: acp.PatchSet(acp.ToolKindExecute), RawInput: acp.PatchSet(json.RawMessage(`{"command":"/bin/zsh -lc 'ls -a'"}`))},
			Options: []acp.PermissionOption{{OptionId: "allow", Kind: acp.PermissionOptionKindAllowOnce, Name: "Allow"}, {OptionId: "reject", Kind: acp.PermissionOptionKindRejectOnce, Name: "Reject"}},
		})
		if err != nil || result.Outcome.Cancelled != nil || result.Outcome.Selected.OptionId == "reject" {
			stop = "cancelled"
		}
	}
	if a.config.MCP != "" && !a.mcpApproval(ctx, req.SessionId, a.config.MCP) {
		stop = "cancelled"
	}
	if holdFirstUpdate {
		update(message[:middle])
	}
	if a.config.Hang {
		<-ctx.Done()
		stop = "cancelled"
	}
	if a.host != "" && stop == "end_turn" {
		if _, err := os.Stat(a.host); err != nil {
			return nil, &acp.RequestError{Code: -32603, Message: "spawn code-mode host " + a.host + ": host executable was not found"}
		}
	}
	if a.config.Question {
		result, err := acp.SendRequest[acp.CreateElicitationResponse](a.conn, ctx, "elicitation/create", map[string]any{
			"mode": "form", "sessionId": req.SessionId, "toolCallId": "question-tool", "message": "Pick one",
			"requestedSchema": map[string]any{"type": "object", "properties": map[string]any{"choice": map[string]any{
				"type": "string", "title": "Which choice?", "oneOf": []any{map[string]any{"const": "a", "title": "A"}, map[string]any{"const": "b", "title": "B"}},
			}}},
		})
		if err != nil || result.Accept == nil {
			stop = "cancelled"
		}
	}
	if stop == "end_turn" {
		update(message[middle:])
	}
	a.mu.Lock()
	last := &a.state.Turns[len(a.state.Turns)-1]
	last.Status, last.CompletedAt = codexappserver.TurnCompleted, time.Now().Unix()
	if stop == "cancelled" {
		last.Status = codexappserver.TurnInterrupted
	}
	entry := &a.state.Items[len(a.state.Items)-1]
	entry.Item.Text = message
	if stop != "end_turn" {
		entry.Item.Text = message[:middle]
	}
	entry.Item.CompletedAtMs = time.Now().UnixMilli()
	a.saveLocked()
	a.mu.Unlock()
	return map[string]any{"stopReason": stop}, nil
}

// quotaCapability is absent unless FAKE_CODEX_ACP_QUOTA is set, as in adapters
// before 2.14.
func quotaCapability() any {
	if os.Getenv("FAKE_CODEX_ACP_QUOTA") == "" {
		return nil
	}
	return map[string]any{}
}
