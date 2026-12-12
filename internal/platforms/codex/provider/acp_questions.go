package codexprovider

import (
	"context"
	"encoding/json"
	"errors"

	acp "github.com/coder/acp-go-sdk"
	"github.com/google/uuid"
	acpexec "github.com/ocman/ocman/internal/platforms/acp"
	"github.com/ocman/ocman/internal/providersupervisor"
)

func (a *acpExecution) question(ctx context.Context, req acpexec.ElicitationRequest) (acp.UnstableCreateElicitationResponse, error) {
	cancelled := acp.UnstableCreateElicitationResponse{Cancel: &acp.UnstableCreateElicitationCancel{}}
	sessionID, active := a.interactionSession(ctx, string(req.SessionID))
	if !active || req.Form == nil {
		return cancelled, nil
	}
	fields, err := acpexec.ParseElicitationSchema(req.Form.RequestedSchema, acpexec.ElicitationParseOptions{RejectCodexSecret: true})
	if err != nil {
		return cancelled, err
	}
	id := "que_" + uuid.NewString()
	props := map[string]any{
		"id": id, "sessionID": sessionID,
		"questions": acpexec.ElicitationV1Questions(fields, req.Form.Message, false),
		"tool":      map[string]any{"callID": req.ToolCallID},
	}
	responses := make(chan acp.UnstableCreateElicitationResponse, 1)
	pr := &providersupervisor.Prompt{
		ID: id, SessionID: sessionID, Question: true, Props: props, Meta: fields, Resolved: make(chan struct{}),
		Deliver: func(value any) error {
			input, ok := value.(questionAnswers)
			if !ok {
				return errors.New("invalid ACP question response")
			}
			result := cancelled
			if len(input) > 0 {
				content, err := acpexec.ResolveElicitationContent(fields, func(_ int, f acpexec.ElicitationField) []string {
					return input[f.Key]
				}, false)
				if err != nil {
					return err
				}
				raw, _ := json.Marshal(map[string]any{"action": "accept", "content": content})
				var accepted acp.UnstableCreateElicitationResponse
				if err := json.Unmarshal(raw, &accepted); err != nil {
					return err
				}
				result = accepted
			}
			select {
			case responses <- result:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		},
	}
	return awaitPrompt(ctx, a.b, "question.asked", pr, responses, cancelled)
}
