package acpbackend

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"sync"

	acp "github.com/coder/acp-go-sdk"
	"github.com/google/uuid"
	"github.com/ocman/ocman/internal/platforms"
	acpexec "github.com/ocman/ocman/internal/platforms/acp"
	"github.com/ocman/ocman/internal/providersupervisor"
)

type interaction struct {
	id, kind, session string
	turn              *turn
	props             map[string]any
	response          chan any
	resolve           func(string, [][]string) (any, error)
	mu                sync.Mutex
	settled           bool
	ctx               context.Context
	prompt            *providersupervisor.Prompt
}

func (b *backend) ask(ctx context.Context, s *session, nativeID acp.SessionId, p *interaction) (any, error) {
	b.mu.Lock()
	t := s.turn
	match := nativeID == acp.SessionId(s.id)
	b.mu.Unlock()
	if t == nil || !match {
		return nil, nil
	}
	t.interactions.Lock()
	if t.ctx.Err() != nil || ctx.Err() != nil {
		t.interactions.Unlock()
		return nil, nil
	}
	p.id, p.session, p.turn = p.kind+"-"+uuid.NewString(), s.id, t
	p.props["id"], p.props["sessionID"] = p.id, s.id
	p.response, p.ctx = make(chan any, 1), ctx
	p.prompt = &providersupervisor.Prompt{
		ID: p.id, SessionID: s.id, Question: p.kind == "question", Props: p.props, Meta: p,
	}
	err := b.prompts.Ask(p.kind+".asked", p.prompt)
	t.interactions.Unlock()
	if err != nil {
		return nil, err
	}
	select {
	case answer := <-p.response:
		return answer, nil
	case <-t.ctx.Done():
	case <-ctx.Done():
	}
	// Prefer a reply that was already published over cancellation.
	select {
	case answer := <-p.response:
		return answer, nil
	default:
	}
	return nil, b.resolveInteraction(p, "cancelled", nil)
}

func (b *backend) pending(sessionID string, questions bool) []platforms.LivePrompt {
	var raw []map[string]any
	if sessionID == "" {
		raw = b.prompts.PendingAll(questions)
	} else {
		raw = b.prompts.Pending(sessionID, questions)
	}
	out := make([]platforms.LivePrompt, len(raw))
	for i, props := range raw {
		out[i] = props
	}
	return out
}

// finishInteractions cancels the turn's pending prompts. It reports false when
// the backend is stopping.
func (b *backend) finishInteractions(t *turn) bool {
	t.interactions.Lock()
	t.cancel()
	t.interactions.Unlock()
	for _, pr := range b.prompts.Find(func(pr *providersupervisor.Prompt) bool {
		return pr.Meta.(*interaction).turn == t
	}) {
		if err := b.resolveInteraction(pr.Meta.(*interaction), "cancelled", nil); err != nil {
			slog.Error("Agent prompt cancellation was refused", "platform", b.opts.Agent.ID, "native_session_id", pr.SessionID, "error", err)
		}
	}
	return b.ctx.Err() == nil
}

func (b *backend) resolveInteraction(p *interaction, decision string, answers [][]string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.settled {
		if decision == "cancelled" {
			return nil
		}
		return platforms.ErrNotFound
	}
	props := map[string]any{"sessionID": p.session, "requestID": p.id}
	typ := p.kind + ".replied"
	var response any
	if decision != "cancelled" {
		if p.ctx.Err() != nil || p.turn.ctx.Err() != nil {
			return platforms.ErrNotFound
		}
		var err error
		response, err = p.resolve(decision, answers)
		if err != nil {
			return err
		}
	}
	switch {
	case p.kind == "permission":
		props["reply"] = decision
		if decision == "cancelled" {
			props["reason"] = "cancelled"
		}
	case decision != "reply":
		typ = "question.rejected"
	default:
		props["answers"] = answers
	}
	// The native callback receives the answer only after its event is published.
	return b.sup.Publish(event(typ, props), func() {
		p.settled = true
		b.prompts.Delete(p.id, p.prompt)
		p.response <- response
	})
}

func (b *backend) replyInteraction(r *http.Request, kind, id, action string) error {
	pr := b.prompts.Get(id)
	if pr == nil {
		return platforms.ErrNotFound
	}
	p := pr.Meta.(*interaction)
	if p.kind+"s" != kind {
		return platforms.ErrNotFound
	}
	var sessionID, requestID, decision string
	var answers [][]string
	switch kind + "/" + action {
	case "permissions/reply":
		var req platforms.RespondPermissionRequest
		if err := providersupervisor.Decode(r, &req); err != nil {
			return err
		}
		sessionID, requestID, decision = req.SessionID, req.PermissionID, req.Reply
		if err := providersupervisor.ValidatePermissionReply(decision); err != nil {
			return err
		}
	case "questions/reply":
		var req platforms.RespondQuestionRequest
		if err := providersupervisor.Decode(r, &req); err != nil {
			return err
		}
		sessionID, requestID, answers, decision = req.SessionID, req.RequestID, req.Answers, "reply"
	case "questions/reject":
		var req platforms.RejectQuestionRequest
		if err := providersupervisor.Decode(r, &req); err != nil {
			return err
		}
		sessionID, requestID, decision = req.SessionID, req.RequestID, "reject"
	default:
		return platforms.ErrUnsupported
	}
	if (sessionID != "" && sessionID != p.session) || (requestID != "" && requestID != id) {
		return platforms.ErrNotFound
	}
	return b.resolveInteraction(p, decision, answers)
}

func (b *backend) permission(ctx context.Context, s *session, req acp.RequestPermissionRequest) (acp.RequestPermissionResponse, error) {
	cancelled := acp.RequestPermissionResponse{Outcome: acp.NewRequestPermissionOutcomeCancelled()}
	b.completeToolCall(s, &req.ToolCall)
	p := &interaction{kind: "permission", props: acpexec.PermissionProperties(req, acpexec.PermissionPropsOptions{AllowEditLocations: true})}
	p.resolve = func(decision string, _ [][]string) (any, error) {
		response, ok := acpexec.SelectPermissionOption(req.Options, decision != "reject")
		if !ok {
			return nil, providersupervisor.WithStatus(http.StatusNotImplemented, fmt.Errorf("temporary approval is not offered by %s", b.opts.Agent.Name))
		}
		return response, nil
	}
	response, err := b.ask(ctx, s, req.SessionId, p)
	if response == nil {
		return cancelled, err
	}
	return response.(acp.RequestPermissionResponse), err
}

// completeToolCall adds what the agent already reported about a call that needs
// permission. ACP describes the call in a request as an update, which can leave
// out anything unchanged, such as the command. What the request says wins. Only
// agents with Replay keep their reported calls in the view.
func (b *backend) completeToolCall(s *session, call *acp.ToolCallUpdate) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, m := range s.view {
		for _, p := range m.parts {
			if p.kind != "tool" || call.ToolCallId == "" || p.tool.ToolCallId != call.ToolCallId {
				continue
			}
			if _, ok := call.Kind.Value(); !ok && p.tool.Kind != "" {
				call.Kind = acp.PatchSet(p.tool.Kind)
			}
			if _, ok := call.RawInput.Value(); !ok && p.tool.RawInput != nil {
				call.RawInput = acp.PatchSet(p.tool.RawInput)
			}
			if _, ok := call.Locations.Value(); !ok && p.tool.Locations != nil {
				call.Locations = acp.PatchSet(p.tool.Locations)
			}
			return
		}
	}
}
