package backend

import (
	"context"
	"errors"
	"net/http"
	"sync"

	acp "github.com/coder/acp-go-sdk"
	"github.com/google/uuid"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/providerprotocol"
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
	err := b.sup.Publish(event(p.kind+".asked", p.props), func() {
		b.mu.Lock()
		b.prompts[p.id] = p
		b.mu.Unlock()
	})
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
	return nil, b.resolveInteraction(p, "cancelled", nil)
}

func (b *backend) pending(sessionID string, questions bool) []platforms.LivePrompt {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := []platforms.LivePrompt{}
	for _, p := range b.prompts {
		if (p.kind == "question") == questions && (sessionID == "" || p.session == sessionID) {
			out = append(out, p.props)
		}
	}
	return out
}

// finishInteractions cancels the turn's pending prompts, retrying
// cancellations the spool did not commit. It reports false when the backend
// is stopping.
func (b *backend) finishInteractions(t *turn) bool {
	t.interactions.Lock()
	t.cancel()
	t.interactions.Unlock()
	var retry *retrier
	for {
		b.mu.Lock()
		var pending []*interaction
		for _, p := range b.prompts {
			if p.turn == t {
				pending = append(pending, p)
			}
		}
		b.mu.Unlock()
		if len(pending) == 0 {
			return b.ctx.Err() == nil
		}
		var err error
		for _, p := range pending {
			err = errors.Join(err, b.resolveInteraction(p, "cancelled", nil))
		}
		if err == nil {
			continue
		}
		if retry == nil {
			retry = b.retrier(pending[0].session, "prompt cancellation")
		}
		if !retry.failed(err) {
			return false
		}
	}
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
	case decision != "reply":
		typ = "question.rejected"
	default:
		props["answers"] = answers
	}
	// The native callback receives the answer only after its event is durable.
	return b.sup.Publish(event(typ, props), func() {
		p.settled = true
		b.mu.Lock()
		delete(b.prompts, p.id)
		b.mu.Unlock()
		p.response <- response
	})
}

func (b *backend) replyInteraction(r *http.Request, kind, id, action string) error {
	b.mu.Lock()
	p := b.prompts[id]
	b.mu.Unlock()
	if p == nil || p.kind+"s" != kind {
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
		if decision != "once" && decision != "always" && decision != "reject" {
			return badRequest("invalid permission reply")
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
	p := &interaction{kind: "permission", props: permissionProperties(req)}
	p.resolve = func(decision string, _ [][]string) (any, error) {
		want := acp.PermissionOptionKindAllowOnce
		if decision == "reject" {
			want = acp.PermissionOptionKindRejectOnce
		}
		for _, option := range req.Options {
			if option.Kind == want {
				return acp.RequestPermissionResponse{Outcome: acp.NewRequestPermissionOutcomeSelected(option.OptionId)}, nil
			}
		}
		if decision == "reject" {
			return cancelled, nil
		}
		return nil, providersupervisor.WithStatus(http.StatusNotImplemented, errors.New("temporary approval is not offered by Antigravity"))
	}
	response, err := b.ask(ctx, s, req.SessionId, p)
	if response == nil {
		return cancelled, err
	}
	return response.(acp.RequestPermissionResponse), err
}

func permissionProperties(req acp.RequestPermissionRequest) map[string]any {
	// No untrusted input is allowed to supply internal permission metadata
	// keys (such as ocmanPreflight). Unknown inputs never wildcard match.
	metadata := map[string]any{"acpToolCall": req.ToolCall, "acpOptions": req.Options}
	kind, patterns := "acp_tool", []string{}
	if req.ToolCall.Kind != nil && *req.ToolCall.Kind == acp.ToolKindExecute {
		input, _ := req.ToolCall.RawInput.(map[string]any)
		if command, _ := input["command"].(string); command != "" {
			kind, patterns = "bash", []string{providerprotocol.ExactPattern(command)}
			metadata["command"] = command
		}
	}
	if len(patterns) == 0 {
		patterns = []string{providerprotocol.ExactPattern(uuid.NewString())}
	}
	return map[string]any{"permission": kind, "patterns": patterns, "always": patterns, "metadata": metadata,
		"tool": map[string]any{"callID": req.ToolCall.ToolCallId}}
}
