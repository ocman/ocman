package queuesvc

import (
	"context"

	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/state"
)

type SwitchSender func(context.Context, state.QueuedMessage, platforms.SendMessageRequest) error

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
	row := state.QueuedMessage{ID: newID(), Platform: source, SessionID: req.SessionID, SwitchTo: target, Text: req.Message, ImagesJSON: encodeImages(req.Images), Model: req.Model, Agent: req.Agent, Reasoning: req.Reasoning, CreatedAt: nowMillis()}
	if err := s.store.EnqueueMessage(ctx, row); err != nil {
		return err
	}
	s.fireNotify(ctx, sessionKey{Platform: source, SessionID: req.SessionID})
	return nil
}
