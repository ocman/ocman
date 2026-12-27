package claudeprovider

import (
	"encoding/json"
	"time"

	"github.com/ocman/ocman/internal/providersupervisor"
)

const preflightCallback = "ocman-preflight"

func (l *live) initializeRequest(suggest bool) map[string]any {
	req := sdkInitializeRequest()
	if suggest {
		// Not a launch flag: a CLI without the option ignores the field.
		req["promptSuggestions"] = true
	}
	hooks := scheduleHooks()
	if l.nativeAuto {
		hooks["PreToolUse"] = []any{map[string]any{
			"matcher": nil, "hookCallbackIds": []string{preflightCallback}, "timeout": 3600,
		}}
	}
	req["hooks"] = hooks
	return req
}

// PreToolUse runs before native approvals. Continue never grants permission:
// Claude's deny rules and classifier still decide after ocman's restrictions.
func (l *live) preflight(p *proc, raw []byte) bool {
	var message struct {
		ID      string `json:"request_id"`
		Request struct {
			Subtype   string          `json:"subtype"`
			Callback  string          `json:"callback_id"`
			ToolUseID string          `json:"tool_use_id"`
			RawInput  json.RawMessage `json:"input"`
			Input     struct {
				Event string         `json:"hook_event_name"`
				Tool  string         `json:"tool_name"`
				Input map[string]any `json:"tool_input"`
			} `json:"-"`
		} `json:"request"`
	}
	if json.Unmarshal(raw, &message) != nil || message.Request.Subtype != "hook_callback" {
		return false
	}
	req := message.Request
	if req.Callback == scheduleCallback {
		l.observeSchedules(p, message.ID, req.RawInput)
		return true
	}
	_ = json.Unmarshal(req.RawInput, &req.Input)
	if !l.nativeAuto || req.Callback != preflightCallback || req.Input.Event != "PreToolUse" || req.Input.Tool == "" {
		// A malformed enforcement callback must not become a nonblocking hook error.
		_ = p.cmd.Process.Kill()
		return true
	}
	if req.Input.Tool == "AskUserQuestion" {
		_ = l.write(p, map[string]any{"type": "control_response", "response": map[string]any{
			"subtype": "success", "request_id": message.ID, "response": map[string]any{}}})
		return true
	}
	translated, _ := json.Marshal(map[string]any{"request_id": message.ID, "request": map[string]any{
		"subtype": "can_use_tool", "ocman_preflight": true, "tool_name": req.Input.Tool,
		"input": req.Input.Input, "tool_use_id": req.ToolUseID,
	}})
	l.ask(p, translated)
	matches := l.prompts.Find(func(pr *providersupervisor.Prompt) bool {
		meta := pr.Meta.(*promptMeta)
		return meta.proc == p && meta.request == message.ID
	})
	if len(matches) > 0 {
		go l.guardPreflight(matches[0], 30*time.Minute)
	}
	return true
}

// Stop the child before Claude's hook timeout, which would otherwise fail open.
// This also bounds a callback waiting while the ocman owner is disconnected.
func (l *live) guardPreflight(pr *providersupervisor.Prompt, timeout time.Duration) {
	meta := pr.Meta.(*promptMeta)
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-pr.Resolved:
	case <-meta.proc.done:
	case <-l.ctx.Done():
	case <-timer.C:
		_ = meta.proc.cmd.Process.Kill()
	}
}

func (l *live) stopPreflightsLocked(p *proc) {
	for _, pr := range l.prompts.Find(func(pr *providersupervisor.Prompt) bool {
		meta := pr.Meta.(*promptMeta)
		return meta.proc == p && meta.preflight
	}) {
		if !l.prompts.Delivered(pr) {
			_ = p.cmd.Process.Kill()
			return
		}
	}
}

func preflightReply(reply string) map[string]any {
	if reply == "reject" {
		return map[string]any{"hookSpecificOutput": map[string]any{
			"hookEventName": "PreToolUse", "permissionDecision": "deny", "permissionDecisionReason": "Blocked by ocman permission rules or reviewer.",
		}}
	}
	return map[string]any{} // continue, never bypass native denials
}
