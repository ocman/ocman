package backend

import (
	"context"
	"errors"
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
	// Prefer a reply that already committed to the spool over cancellation.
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

// finishInteractions cancels the turn's pending prompts, retrying
// cancellations the spool did not commit. It reports false when the backend
// is stopping.
func (b *backend) finishInteractions(t *turn) bool {
	t.interactions.Lock()
	t.cancel()
	t.interactions.Unlock()
	var retry *retrier
	for {
		pending := b.prompts.Find(func(pr *providersupervisor.Prompt) bool {
			return pr.Meta.(*interaction).turn == t
		})
		if len(pending) == 0 {
			return b.ctx.Err() == nil
		}
		var err error
		for _, pr := range pending {
			err = errors.Join(err, b.resolveInteraction(pr.Meta.(*interaction), "cancelled", nil))
		}
		if err == nil {
			continue
		}
		if retry == nil {
			retry = b.retrier(pending[0].SessionID, "prompt cancellation")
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
		if decision == "cancelled" {
			props["reason"] = "cancelled"
		}
	case decision != "reply":
		typ = "question.rejected"
	default:
		props["answers"] = answers
	}
	// The native callback receives the answer only after its event is durable.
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
	p := &interaction{kind: "permission", props: acpexec.PermissionProperties(req, acpexec.PermissionPropsOptions{AllowEditLocations: true})}
	p.resolve = func(decision string, _ [][]string) (any, error) {
		response, ok := acpexec.SelectPermissionOption(req.Options, decision != "reject")
		if !ok {
			return nil, providersupervisor.WithStatus(http.StatusNotImplemented, errors.New("temporary approval is not offered by Antigravity"))
		}
		return response, nil
	}
	response, err := b.ask(ctx, s, req.SessionId, p)
	if response == nil {
		return cancelled, err
	}
	return response.(acp.RequestPermissionResponse), err
}
