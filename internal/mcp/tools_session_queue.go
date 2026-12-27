package mcp

import (
	"context"
	"errors"
	"slices"
	"strings"

	mcplib "github.com/mark3labs/mcp-go/mcp"
	"github.com/ocman/ocman/internal/platforms"
)

// QueuedSession says whether a prompt sent with queue reached the recipient or
// is held under MessageID.
type QueuedSession struct {
	Platform  string `json:"platform"`
	SessionID string `json:"session_id"`
	Sent      bool   `json:"sent"`
	Queued    bool   `json:"queued"`
	MessageID string `json:"message_id,omitempty"`
}

// HeldMessages lists a session's held messages in delivery order.
type HeldMessages struct {
	Platform  string        `json:"platform"`
	SessionID string        `json:"session_id"`
	Messages  []HeldMessage `json:"messages"`
	// Incomplete means the platform's own queue could not be read.
	Incomplete bool `json:"incomplete,omitempty"`
}

// HeldMessage is a compact row: Text is a preview.
type HeldMessage struct {
	ID          string `json:"id"`
	Text        string `json:"text"`
	Source      string `json:"source"` // agent or other
	Cancellable bool   `json:"cancellable"`
	HasImages   bool   `json:"hasImages,omitempty"`
	SwitchTo    string `json:"switchTo,omitempty"`
	Blocked     bool   `json:"blocked,omitempty"`
	Error       string `json:"error,omitempty"`
	TimeCreated int64  `json:"timeCreated"`
}

// CancelledMessage confirms a held message was dropped before delivery.
type CancelledMessage struct {
	Platform  string `json:"platform"`
	SessionID string `json:"session_id"`
	MessageID string `json:"message_id"`
	Cancelled bool   `json:"cancelled"`
}

// Queue refusals. Their text is shown to the calling agent.
var (
	ErrHeldByOther      = errors.New("message was not queued by this session through ocman.sessions; only the session that queued it, or the user from the dashboard, can remove it")
	ErrNotHeld          = errors.New("message is not held in this session's queue; it may already have been delivered or removed")
	ErrHeldUnknown      = errors.New("message is not in ocman's queue and the platform's own queue could not be read; it may already have been delivered")
	ErrQueueAfterSwitch = errors.New("the recipient just switched platforms and needs a first message before it can hold others; send without queue, or wait for the user")
	ErrSessionReadOnly  = errors.New("session is read-only in ocman")
	ErrSessionChanging  = errors.New("another change to this session is in progress; nothing was changed, retry shortly")
	ErrCallerPending    = errors.New("the calling session has no Ocman session ID yet; retry shortly")
	ErrCallerUnverified = errors.New("could not verify the calling session")
)

var queueRefusals = []error{ErrHeldByOther, ErrNotHeld, ErrHeldUnknown, ErrQueueAfterSwitch, ErrSessionReadOnly, ErrSessionChanging, ErrCallerPending, ErrCallerUnverified}

var (
	queuedAction = sessionAction{name: "queued", description: "Lists the messages held for a session until its current turn ends, in delivery order, including the user's. text is a preview. cancellable marks those you may cancel. blocked messages were set aside after repeated failures, with the reason in error.", example: `{"action":"queued","session_id":"ocm_recipient"}`, required: []string{"session_id"}, optional: []string{"platform"}, output: "{platform, session_id, messages: {id, text, source: agent|other, cancellable, hasImages?, switchTo?, blocked?, error?, timeCreated}[], incomplete?}"}

	cancelQueuedAction = sessionAction{name: "cancel_queued", description: "Cancels a held message that this session queued with send and queue true, by the message_id from send or queued. Messages queued by the user, by ocman or by another session are refused.", example: `{"action":"cancel_queued","session_id":"ocm_recipient","message_id":"q_1"}`, required: []string{"session_id", "message_id"}, optional: []string{"platform"}, output: "{platform, session_id, message_id, cancelled: true}"}

	queueArgument     = mcplib.WithBoolean("queue", mcplib.Description("send: hold the prompt until the recipient's current turn ends instead of delivering it mid-turn."))
	messageIDArgument = mcplib.WithString("message_id", mcplib.Description("cancel_queued: the held message's ID."))

	queueRules = []string{
		"send with queue: sent true means the recipient's platform accepted the prompt; queued true means ocman holds it under message_id and delivers it when the current turn ends. Never send a queued prompt again: ocman retries it, then sets it aside as blocked after repeated failures (see queued)",
		"send with queue: an idle recipient that already holds messages, or whose last message has no reply yet, waits for the recovery sweep, which checks about once a minute and delivers one message per turn",
		"queued is read-only; cancel_queued changes state and only drops messages queued by the same calling session. Messages from callers without session context can be cancelled by any caller of this tool. Session context identifies the caller but does not authenticate it",
		"queued lists what this ocman and the platform hold, not follow-ups held by another machine's own ocman; incomplete true means the platform's own queue could not be read, so messages the user queued there may be missing",
	}
	queueErrors = func() []string {
		out := []string{"queue must be a boolean", "message_id is required", "session queues are unavailable"}
		for _, err := range queueRefusals {
			out = append(out, err.Error())
		}
		return out
	}()
)

type sessionQueuer interface {
	QueueSessionMessage(ctx context.Context, caller *SessionCaller, platform, sessionID, prompt string) (QueuedSession, error)
	HeldSessionMessages(ctx context.Context, caller *SessionCaller, platform, sessionID string) (HeldMessages, error)
	CancelHeldMessage(ctx context.Context, caller *SessionCaller, platform, sessionID, messageID string) (CancelledMessage, error)
}

// queueRequested refuses a malformed flag: reading it as false would interrupt
// the turn the caller meant to wait for.
func queueRequested(req mcplib.CallToolRequest) (bool, error) {
	value, present := req.GetArguments()["queue"]
	if !present {
		return false, nil
	}
	queue, ok := value.(bool)
	if !ok {
		return false, errors.New("queue must be a boolean")
	}
	return queue, nil
}

func (t *sessionTools) sendQueued(ctx context.Context, req mcplib.CallToolRequest, platform, id, prompt string) *mcplib.CallToolResult {
	return t.withQueue(req, func(q sessionQueuer, caller *SessionCaller) (any, error) {
		return q.QueueSessionMessage(ctx, caller, platform, id, prompt)
	})
}

func (t *sessionTools) queued(ctx context.Context, req mcplib.CallToolRequest) *mcplib.CallToolResult {
	platform, id, refusal := queueTarget(req)
	if refusal != nil {
		return refusal
	}
	return t.withQueue(req, func(q sessionQueuer, caller *SessionCaller) (any, error) {
		return q.HeldSessionMessages(ctx, caller, platform, id)
	})
}

func (t *sessionTools) cancelQueued(ctx context.Context, req mcplib.CallToolRequest) *mcplib.CallToolResult {
	platform, id, refusal := queueTarget(req)
	if refusal != nil {
		return refusal
	}
	messageID := strings.TrimSpace(req.GetString("message_id", ""))
	if messageID == "" {
		return mcplib.NewToolResultError("message_id is required")
	}
	return t.withQueue(req, func(q sessionQueuer, caller *SessionCaller) (any, error) {
		return q.CancelHeldMessage(ctx, caller, platform, id, messageID)
	})
}

func queueTarget(req mcplib.CallToolRequest) (platform, id string, refusal *mcplib.CallToolResult) {
	if id = strings.TrimSpace(req.GetString("session_id", "")); id == "" {
		return "", "", mcplib.NewToolResultError("session_id is required")
	}
	platform, err := req.RequireString("platform")
	if _, present := req.GetArguments()["platform"]; present && err != nil {
		return "", "", mcplib.NewToolResultError("platform must be a string")
	}
	return strings.TrimSpace(platform), id, nil
}

func (t *sessionTools) withQueue(req mcplib.CallToolRequest, run func(sessionQueuer, *SessionCaller) (any, error)) *mcplib.CallToolResult {
	queuer, ok := t.svc.(sessionQueuer)
	if !ok {
		return mcplib.NewToolResultError("session queues are unavailable")
	}
	caller, err := SessionCallerFromRequest(req)
	if err != nil {
		return mcplib.NewToolResultError(err.Error())
	}
	result, err := run(queuer, caller)
	if err == nil {
		return toolResultJSON(result)
	}
	var ambiguous AmbiguousSessionError
	switch i := slices.IndexFunc(queueRefusals, func(refusal error) bool { return errors.Is(err, refusal) }); {
	case i >= 0:
		return mcplib.NewToolResultError(queueRefusals[i].Error())
	case errors.Is(err, platforms.ErrNotFound):
		return mcplib.NewToolResultError("session not found")
	case errors.As(err, &ambiguous):
		return mcplib.NewToolResultError(ambiguous.Error())
	}
	return mcplib.NewToolResultError("session request failed")
}
