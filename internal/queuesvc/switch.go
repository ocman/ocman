package queuesvc

import (
	"context"

	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/state"
)

// SwitchSender holds the conversation lock through the durable receipt. It
// calls reserve before committing a cutover, while preparation can still fail.
type SwitchSender func(ctx context.Context, row state.QueuedMessage, req platforms.SendMessageRequest, reserve func(platform, id string) error) (SwitchDelivery, error)

type SwitchDelivery struct {
	Send    func(context.Context) error
	Release func()
}

// WithFailureReason words send errors for clients; "" keeps the general text.
func (s *Service) WithFailureReason(reason func(error) string) { s.reason = reason }

func (s *Service) WithSwitchSender(send SwitchSender) { s.switchSend = send }

// EnqueueSwitch runs under the conversation switch fence. Never fast-path
// this row: only idle dispatch can change the active execution.
func (s *Service) EnqueueSwitch(ctx context.Context, source, target string, req platforms.SendMessageRequest) error {
	if s.beginAdmission != nil {
		finish, err := s.beginAdmission(ctx, source)
		if err != nil {
			return err
		}
		defer finish()
	}
	row := state.QueuedMessage{ID: newID(), Platform: source, SessionID: req.SessionID, SwitchTo: target, Text: req.Message, ImagesJSON: encodeImages(req.Images), Model: req.Model, Agent: req.Agent, Reasoning: req.Reasoning, ExpandAsides: req.ExpandAsides, CreatedAt: nowMillis()}
	if err := s.store.EnqueueMessage(ctx, row); err != nil {
		return err
	}
	s.fireNotify(ctx, sessionKey{Platform: source, SessionID: req.SessionID})
	return nil
}
