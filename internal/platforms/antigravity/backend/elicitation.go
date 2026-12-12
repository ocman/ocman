package backend

import (
	"context"

	acp "github.com/coder/acp-go-sdk"
	acpexec "github.com/ocman/ocman/internal/platforms/acp"
)

func (b *backend) elicit(ctx context.Context, s *session, req acpexec.ElicitationRequest) (acp.UnstableCreateElicitationResponse, error) {
	cancelled := acp.UnstableCreateElicitationResponse{Cancel: &acp.UnstableCreateElicitationCancel{Action: "cancel"}}
	if req.Form == nil {
		return cancelled, nil
	}
	fields, err := acpexec.ParseElicitationSchema(req.Form.RequestedSchema, acpexec.ElicitationParseOptions{
		StrictConstraints: true, MaxFields: 20,
	})
	if err != nil {
		return cancelled, nil
	}
	questions := acpexec.ElicitationV1Questions(fields, req.Form.Message, true)
	p := &interaction{kind: "question", props: map[string]any{"questions": questions, "tool": map[string]any{"callID": req.ToolCallID}}}
	p.resolve = func(decision string, answers [][]string) (any, error) {
		if decision == "reject" {
			return acp.UnstableCreateElicitationResponse{Decline: &acp.UnstableCreateElicitationDecline{Action: "decline"}}, nil
		}
		if len(answers) != len(fields) {
			return nil, badRequest("invalid number of answers")
		}
		content, err := acpexec.ResolveElicitationContent(fields, func(i int, _ acpexec.ElicitationField) []string {
			return answers[i]
		}, true)
		if err != nil {
			return nil, badRequest(err.Error())
		}
		return acp.UnstableCreateElicitationResponse{Accept: &acp.UnstableCreateElicitationAccept{Action: "accept", Content: content}}, nil
	}
	response, err := b.ask(ctx, s, req.SessionID, p)
	if response == nil {
		return cancelled, err
	}
	return response.(acp.UnstableCreateElicitationResponse), err
}
