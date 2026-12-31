package codexprovider

import (
	"context"
	"errors"
	"fmt"

	acp "github.com/coder/acp-go-sdk"
	"github.com/google/uuid"
	"github.com/ocman/ocman/internal/platforms"
	acpexec "github.com/ocman/ocman/internal/platforms/acp"
	"github.com/ocman/ocman/internal/providersupervisor"
)

func (a *acpExecution) permission(ctx context.Context, req acp.RequestPermissionRequest) (acp.RequestPermissionResponse, error) {
	cancelled := acp.RequestPermissionResponse{Outcome: acp.NewRequestPermissionOutcomeCancelled()}
	sessionID, active := a.interactionSession(ctx, string(req.SessionId))
	if !active {
		return cancelled, nil
	}
	tool := a.nameMCPApproval(&req)
	id := "per_" + uuid.NewString()
	props := acpexec.PermissionProperties(req, acpexec.PermissionPropsOptions{
		MergeRawInput: true, AllowEditLocations: true, FallbackToCallID: true, Unwrap: unwrapShell,
	})
	if tool != "" {
		props["permission"], props["patterns"], props["always"] = tool, []string{"*"}, []string{"*"}
	}
	props["id"], props["sessionID"] = id, sessionID
	responses := make(chan acp.RequestPermissionResponse, 1)
	pr := &providersupervisor.Prompt{
		ID: id, SessionID: sessionID, Props: props, Resolved: make(chan struct{}),
		Deliver: func(value any) error {
			decision, ok := value.(approval)
			if !ok {
				return errors.New("invalid ACP approval response")
			}
			response, ok := acpexec.SelectPermissionOption(req.Options, decision.accept)
			if !ok {
				return fmt.Errorf("%w: adapter offers no allow-once option", platforms.ErrUnsupported)
			}
			select {
			case responses <- response:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		},
	}
	return awaitPrompt(ctx, a.b, "permission.asked", pr, responses, cancelled)
}
