package claudeprovider

import (
	"encoding/json"
	"maps"
	"strings"
	"sync/atomic"
	"time"

	"github.com/google/uuid"

	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/providersupervisor"
)

// promptMeta holds Claude-specific state attached to a tracked prompt.
type promptMeta struct {
	proc      *proc
	request   string // claude's request_id
	input     map[string]any
	preflight bool
}

// ask turns a control request into a v1 prompt. Subagent requests carry the
// top-level session id, so their prompts surface on the session the user sees.
func (l *live) ask(p *proc, raw []byte) {
	var m struct {
		RequestID string `json:"request_id"`
		Request   struct {
			Subtype        string         `json:"subtype"`
			Preflight      bool           `json:"ocman_preflight"`
			ToolName       string         `json:"tool_name"`
			Input          map[string]any `json:"input"`
			ToolUseID      string         `json:"tool_use_id"`
			AgentID        string         `json:"agent_id"`
			Suggestions    []any          `json:"permission_suggestions"`
			BlockedPath    string         `json:"blocked_path"`
			DecisionReason string         `json:"decision_reason"`
			Title          string         `json:"title"`
			DisplayName    string         `json:"display_name"`
			Description    string         `json:"description"`
		} `json:"request"`
	}
	if json.Unmarshal(raw, &m) != nil {
		return
	}
	req := m.Request
	if req.Subtype != "can_use_tool" {
		_ = l.write(p, map[string]any{"type": "control_response", "response": map[string]any{
			"subtype": "error", "request_id": m.RequestID, "error": "unsupported control request: " + req.Subtype}})
		return
	}
	if req.Input == nil {
		req.Input = map[string]any{}
	}
	isQuestion := req.ToolName == "AskUserQuestion"
	tool := map[string]any{"callID": req.ToolUseID}
	typ := "permission.asked"
	var props map[string]any
	if isQuestion {
		props = map[string]any{"id": "que_" + uuid.NewString(), "sessionID": p.id, "questions": v1Questions(req.Input), "tool": tool}
		typ = "question.asked"
	} else {
		permission, patterns := toolPermission(req.ToolName, req.Input)
		metadata := maps.Clone(req.Input)
		metadata["tool"] = req.ToolName
		metadata["ocmanPreflight"] = req.Preflight // reserved; tool input cannot select the permission flow
		for key, value := range map[string]string{"blocked_path": req.BlockedPath, "decision_reason": req.DecisionReason,
			"title": req.Title, "display_name": req.DisplayName, "description": req.Description} {
			if value != "" {
				metadata[key] = value
			}
		}
		if len(req.Suggestions) > 0 {
			metadata["permission_suggestions"] = req.Suggestions
		}
		if req.AgentID != "" {
			metadata["agentID"] = req.AgentID
		}
		props = map[string]any{"id": "per_" + uuid.NewString(), "sessionID": p.id, "permission": permission,
			"patterns": patterns, "always": patterns, "metadata": metadata, "tool": tool}
	}
	meta := &promptMeta{proc: p, request: m.RequestID, input: req.Input, preflight: req.Preflight}
	pr := &providersupervisor.Prompt{
		ID:        props["id"].(string),
		SessionID: p.id,
		Question:  isQuestion,
		Props:     props,
		Meta:      meta,
		Resolved:  make(chan struct{}),
		Deliver: func(response any) error {
			return l.write(meta.proc, map[string]any{"type": "control_response", "response": map[string]any{
				"subtype": "success", "request_id": meta.request, "response": response}})
		},
	}
	// Only a spooled prompt exists: one no consumer can see is never
	// answerable, and publishFailed stops its child.
	if err := l.prompts.Ask(typ, pr); err != nil {
		l.publishFailed(p.id, err)
	}
}

// v1Questions converts AskUserQuestion input to OpenCode's question shape.
func v1Questions(input map[string]any) []map[string]any {
	raw, _ := input["questions"].([]any)
	out := make([]map[string]any, 0, len(raw))
	for _, item := range raw {
		q, _ := item.(map[string]any)
		multi, _ := q["multiSelect"].(bool)
		options, _ := q["options"].([]any)
		if options == nil {
			options = []any{}
		}
		out = append(out, map[string]any{"question": q["question"], "header": q["header"], "options": options, "multiple": multi, "custom": true})
	}
	return out
}

func (l *live) resolvingLocked(id string) bool { return l.prompts.HasResolving(id) }

// settleIfDeferred publishes the turn end trySettle held back for the
// session's in-flight prompt record, now that the record is spooled.
func (l *live) settleIfDeferred(id string) {
	l.mu.Lock()
	status, held := l.deferred[id]
	if held {
		p := l.procs[id]
		if len(l.waits[id]) > 0 || l.resolvingLocked(id) || p != nil && p.busy {
			held = false
		} else {
			delete(l.deferred, id)
		}
	}
	gen := l.accepted[id]
	l.mu.Unlock()
	if held {
		l.settle(id, status, gen)
	}
}

// recordRetry and settleRetry are the first delays (nanoseconds) of the
// durable-publication retries, doubling to a minute.
var recordRetry, settleRetry atomic.Int64

func init() {
	recordRetry.Store(int64(time.Second))
	settleRetry.Store(int64(time.Second))
}

func (l *live) replyPermission(id string, req platforms.RespondPermissionRequest) error {
	if err := providersupervisor.ValidatePermissionReply(req.Reply); err != nil {
		return err
	}
	// "always" is remembered by ocman, never written into Claude's settings.
	return l.prompts.Answer(id, false, func(pr *providersupervisor.Prompt) any {
		meta := pr.Meta.(*promptMeta)
		if meta.preflight {
			return preflightReply(req.Reply)
		}
		if req.Reply == "reject" {
			return map[string]any{"behavior": "deny", "message": "The user rejected this tool call."}
		}
		return map[string]any{"behavior": "allow", "updatedInput": meta.input}
	}, "permission.replied", func(pr *providersupervisor.Prompt) map[string]any {
		return map[string]any{"sessionID": pr.SessionID, "requestID": id, "reply": req.Reply}
	})
}

func (l *live) replyQuestion(id string, answers [][]string) error {
	// Claude keys answers by question text and needs the original questions.
	return l.prompts.Answer(id, true, func(pr *providersupervisor.Prompt) any {
		meta := pr.Meta.(*promptMeta)
		byText := map[string]any{}
		questions, _ := meta.input["questions"].([]any)
		for i, item := range questions {
			q, _ := item.(map[string]any)
			if text, _ := q["question"].(string); text != "" && i < len(answers) {
				byText[text] = strings.Join(answers[i], ", ")
			}
		}
		input := maps.Clone(meta.input)
		input["answers"] = byText
		return map[string]any{"behavior": "allow", "updatedInput": input}
	}, "question.replied", func(pr *providersupervisor.Prompt) map[string]any {
		return map[string]any{"sessionID": pr.SessionID, "requestID": id, "answers": answers}
	})
}

func (l *live) rejectQuestion(id string) error {
	return l.prompts.Answer(id, true, func(*providersupervisor.Prompt) any {
		return map[string]any{"behavior": "deny", "message": "The user dismissed the question."}
	}, "question.rejected", func(pr *providersupervisor.Prompt) map[string]any {
		return map[string]any{"sessionID": pr.SessionID, "requestID": id}
	})
}

// cancel resolves prompts claude no longer waits for: a
// control_cancel_request (interrupt) names one, an exited child (request "")
// all of its own.
func (l *live) cancel(p *proc, request string) {
	l.prompts.CancelMatching(request == "", func(pr *providersupervisor.Prompt) bool {
		meta := pr.Meta.(*promptMeta)
		return meta.proc == p && (request == "" || meta.request == request)
	})
}

// pendingPrompts lists unanswered prompts for reconciliation (RefreshPermissions).
func (l *live) pendingPrompts(sessionID string, questions bool) []map[string]any {
	return l.prompts.Pending(sessionID, questions)
}
