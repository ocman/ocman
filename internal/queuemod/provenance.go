package queuemod

import (
	"context"

	"github.com/ocman/ocman/internal/platforms"
)

// HeldMessage is a held follow-up with who queued it
// (state.QueuedMessage.QueuedBy), which never reaches the browser.
type HeldMessage struct {
	MessageView
	QueuedBy string
}

// QueuedWithProvenance is Queued for callers that must not mistake an
// unreadable platform queue for an empty one: complete is false when only
// ocman's own messages could be listed.
func (s *Module) QueuedWithProvenance(ctx context.Context, platform, sessionID string) (messages []HeldMessage, complete bool, err error) {
	if _, ok := s.d.Adapter(ctx, platform, sessionID); !ok {
		return nil, false, platforms.ErrPlatformUnreachable
	}
	rows, err := s.queue.List(ctx, platform, sessionID)
	if err != nil {
		return nil, false, err
	}
	native, nativeErr := s.nativeQueued(ctx, platform, sessionID)
	for _, view := range native {
		messages = append(messages, HeldMessage{MessageView: view})
	}
	for _, m := range rows {
		messages = append(messages, HeldMessage{MessageView: toQueuedMessageView(m), QueuedBy: m.QueuedBy})
	}
	return messages, nativeErr == nil, nil
}
