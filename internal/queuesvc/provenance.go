package queuesvc

import (
	"context"
	"errors"
)

// Receipt says what became of an enqueued message. Sent means the platform
// accepted it; otherwise it is held under ID.
type Receipt struct {
	ID   string
	Sent bool
}

var (
	// ErrNotHeld reports a message that was delivered, removed or never here.
	ErrNotHeld = errors.New("message is not held in this session's queue")
	// ErrNotRemovable reports a held message the caller may not remove.
	ErrNotRemovable = errors.New("message was queued by someone else")
)

// RemoveIf deletes a held message when allowed accepts its provenance. Unlike
// Remove it waits for a running delivery of the same session, until ctx ends, so
// success means the message was not sent and never will be.
func (s *Service) RemoveIf(ctx context.Context, platformID, sessionID, id string, allowed func(queuedBy string) bool) error {
	key := sessionKey{Platform: platformID, SessionID: sessionID}
	unlock, err := s.lockForContext(ctx, key)
	if err != nil {
		return err
	}
	defer unlock()
	rows, err := s.store.ListQueuedMessages(ctx, platformID, sessionID)
	if err != nil {
		return err
	}
	for _, m := range rows {
		if m.ID != id || s.receipts.isDelivered(id) {
			continue
		}
		if !allowed(m.QueuedBy) {
			return ErrNotRemovable
		}
		removed, err := s.store.DeleteQueuedMessage(ctx, id)
		if err != nil {
			return err
		}
		if !removed {
			return ErrNotHeld
		}
		s.fireNotify(ctx, key)
		return nil
	}
	return ErrNotHeld
}
