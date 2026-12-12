package codexprovider

import (
	"context"

	log "github.com/sirupsen/logrus"

	acpexec "github.com/ocman/ocman/internal/platforms/acp"
	"github.com/ocman/ocman/internal/providersupervisor"
)

// approval and questionAnswers are the decisions handed to an ACP callback.
// questionAnswers maps question IDs to their answers; empty cancels.
type approval struct{ accept bool }

type questionAnswers map[string][]string

func (b *backend) replyPermission(id string, reply string) error {
	if err := providersupervisor.ValidatePermissionReply(reply); err != nil {
		return err
	}
	decision := approval{accept: reply != "reject"} // ocman remembers "always" itself
	return b.prompts.Answer(id, false, func(*providersupervisor.Prompt) any { return decision },
		"permission.replied", func(pr *providersupervisor.Prompt) map[string]any {
			return map[string]any{"sessionID": pr.SessionID, "requestID": id, "reply": reply}
		})
}

// replyQuestion answers questions in order; Codex keys answers by question id.
func (b *backend) replyQuestion(id string, answers [][]string) error {
	return b.prompts.Answer(id, true, func(pr *providersupervisor.Prompt) any {
		fields, _ := pr.Meta.([]acpexec.ElicitationField)
		out := questionAnswers{}
		for i, f := range fields {
			if i < len(answers) {
				out[f.Key] = answers[i]
			}
		}
		return out
	}, "question.replied", func(pr *providersupervisor.Prompt) map[string]any {
		return map[string]any{"sessionID": pr.SessionID, "requestID": id, "answers": answers}
	})
}

func (b *backend) rejectQuestion(id string) error {
	return b.prompts.Answer(id, true, func(*providersupervisor.Prompt) any { return questionAnswers{} },
		"question.rejected", func(pr *providersupervisor.Prompt) map[string]any {
			return map[string]any{"sessionID": pr.SessionID, "requestID": id}
		})
}

// cancelPrompt resolves a prompt Codex no longer waits for.
func (b *backend) cancelPrompt(id string) {
	pr := b.prompts.Get(id)
	if pr == nil {
		return
	}
	if err := b.prompts.CancelPrompt(id); err != nil {
		log.WithError(err).WithField("sessionID", pr.SessionID).Error("codex: a prompt's cancellation could not be spooled")
	}
}

// pendingPrompts lists unanswered prompts for reconciliation.
func (b *backend) pendingPrompts(sessionID string, questions bool) []map[string]any {
	return b.prompts.Pending(sessionID, questions)
}

func awaitPrompt[T any](ctx context.Context, b *backend, eventType string, pr *providersupervisor.Prompt, responses <-chan T, cancelled T) (T, error) {
	if err := b.prompts.Ask(eventType, pr); err != nil {
		return cancelled, nil
	}
	defer b.cancelPrompt(pr.ID)
	select {
	case result := <-responses:
		select {
		case <-pr.Resolved:
			return result, nil
		case <-ctx.Done():
		}
	case <-ctx.Done():
	}
	return cancelled, nil
}
