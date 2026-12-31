package queuesvc

import (
	"cmp"
	"context"
	"errors"
	"fmt"

	log "github.com/sirupsen/logrus"

	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/state"
)

// completionState is the lifecycle read already made by a guarded sweep.
// The guard generation must still match before it can be used for draining.
type completionState struct {
	messageID string
	createdAt int64
	running   bool
	completed bool
	ok        bool
}

// failedSend is what clients see about an error nobody worded for them.
const failedSend = "The message could not be delivered."

// Flush sends the single oldest queued message on an authoritative idle edge.
// Exactly one message is sent per call. On a send error the head stays queued
// for a later edge. platformID is required: session IDs are owner-scoped.
func (s *Service) Flush(ctx context.Context, platformID, sessionID string) {
	key := sessionKey{Platform: platformID, SessionID: sessionID}
	unlock := s.lockFor(key)
	defer unlock()
	s.clearDrainedSinceIdle(key)
	// Trust the edge regardless of session.status event ordering or a failed
	// status read. Otherwise the queue may be stranded with no second edge.
	s.drainHead(ctx, key, true, nil)
}

// drainHead sends the oldest queued message. The caller holds the session
// lock. Flush trusts its idle edge; enqueue and Sweep gate on turn status.
// A guarded sweep passes its existing read after checking guard generation.
// It returns the ID of the message the platform accepted, if any.
func (s *Service) drainHead(ctx context.Context, key sessionKey, trustIdle bool, prior *completionState) (sent string) {
	if s.startBlocked != nil && s.startBlocked(ctx, key.SessionID) {
		return
	}
	sessionID := key.SessionID
	completion, hasCompletion := s.status.(completionInferer)
	// LatestMessageState reports running too, so it is the only status read
	// when available. Older status readers still gate on TurnRunning.
	if !trustIdle && !hasCompletion {
		if running, ok := s.status.TurnRunning(ctx, key.Platform, sessionID); ok && running {
			return
		}
	}

	leave := func() {}
	if s.deliveryFence != nil {
		release, err := s.deliveryFence(ctx, key.Platform, sessionID)
		if err != nil {
			if !errors.Is(err, ErrDeferred) {
				log.WithError(err).WithFields(log.Fields{"session_id": sessionID, "platform": key.Platform}).
					Warn("queuesvc: admitting queued delivery")
			}
			return
		}
		// Released after the dequeue below, including on shutdown.
		leave = release
		defer func() { leave() }()
	}

	head, err := s.unsentHead(ctx, key)
	if err != nil {
		log.WithError(err).WithFields(log.Fields{"platform": key.Platform, "session_id": sessionID}).
			Warn("queuesvc: reading queue head")
		return
	}
	automatic := head != nil && state.IsAgentQueued(head.QueuedBy)
	if reader, ok := s.status.(externalReader); ok && automatic && reader.External(ctx, key.Platform, sessionID) {
		// Only the user may continue this session. Agents' messages wait for
		// that, and must not keep the user's own message waiting.
		if head, err = s.userHead(ctx, key); err != nil {
			log.WithError(err).WithFields(log.Fields{"platform": key.Platform, "session_id": sessionID}).
				Warn("queuesvc: reading the user's queued message")
			return
		}
		automatic = false
	}
	if head == nil {
		return
	}

	var latest completionState
	if hasCompletion {
		if prior != nil {
			latest = *prior
		} else {
			latest.messageID, latest.createdAt, latest.running, latest.completed, latest.ok = completion.LatestMessageState(ctx, head.Platform, sessionID)
		}
		if !trustIdle && (!latest.ok || latest.running) {
			return
		}
	}
	req := platforms.SendMessageRequest{
		SessionID:          head.SessionID,
		Message:            head.Text,
		Images:             decodeImages(head.ImagesJSON),
		Model:              head.Model,
		Agent:              head.Agent,
		Reasoning:          head.Reasoning,
		PreserveSelections: head.PreserveSelections,
		ExpandAsides:       head.ExpandAsides,
		Automatic:          automatic,
	}
	send := func(ctx context.Context) error { return s.sender.SendNow(ctx, head.Platform, req) }
	var prepareErr error
	if head.SwitchTo != "" {
		if s.switchSend == nil {
			return
		}
		// SwitchForSend takes the exclusive fence and rechecks the head.
		leave()
		leave = func() {}
		// A second switch for this conversation cannot acquire the root lock
		// while we own it. Its destination is a private binding of that root.
		var unlock func()
		reserve := func(platform, id string) error {
			dst := sessionKey{Platform: platform, SessionID: id}
			if dst != key {
				unlock = s.lockFor(dst)
				if hasCompletion {
					latest.messageID, latest.createdAt, _, _, _ = completion.LatestMessageState(ctx, platform, id)
				}
				key = dst
			}
			return ctx.Err()
		}
		plan, err := s.switchSend(ctx, *head, req, reserve)
		if plan.Release != nil {
			defer plan.Release()
		}
		if unlock != nil {
			defer unlock()
		}
		send, prepareErr = plan.Send, err
		if err != nil {
			key = sessionKey{Platform: head.Platform, SessionID: head.SessionID}
		}
	} else if preparer, ok := s.sender.(SendPreparer); ok {
		send, prepareErr = preparer.PrepareSend(ctx, head.Platform, req)
	}
	if ctx.Err() != nil && (head.SwitchTo == "" || prepareErr != nil) {
		return // A cancelled pre-send read must leave the payload held.
	}
	// Admission is complete. Finish delivery and its durable receipt even
	// if the caller stops while the upstream accepts the prompt.
	ctx = context.WithoutCancel(ctx)
	err = prepareErr
	if err == nil {
		err = send(ctx)
	}
	if err != nil {
		if errors.Is(err, ErrDeferred) || errors.Is(err, platforms.ErrUserMustContinue) {
			return // a wait, not a delivery failure
		}
		// Count failures so an unsendable head cannot block every later
		// message forever. The head remains queued for retry until set aside.
		// Clients see the reason; the log keeps the error, which can quote an
		// upstream response.
		reason := failedSend
		if s.reason != nil {
			reason = cmp.Or(s.reason(err), failedSend)
		}
		var blocked bool
		var recErr error
		if errors.Is(err, platforms.ErrDeliveryUnconfirmed) {
			// The agent may have it, so only the user may send it again.
			s.setUnconfirmed(head.ID, reason)
			blocked, recErr = true, s.blockUnconfirmed(ctx, head.ID, reason)
		} else {
			blocked, recErr = s.store.RecordQueuedMessageFailure(ctx, head.ID, reason)
		}
		if recErr != nil {
			log.WithError(recErr).WithFields(log.Fields{"platform": key.Platform, "session_id": sessionID, "message_id": head.ID}).Warn("queuesvc: recording send failure")
		}
		entry := log.WithError(err).WithFields(log.Fields{"platform": key.Platform, "session_id": sessionID, "message_id": head.ID})
		if blocked {
			entry.Error("queuesvc: queued message set aside after failing to send")
		} else {
			entry.Warn("queuesvc: sending queued message")
		}
		if blocked || head.LastError != reason {
			s.fireNotify(ctx, key) // the queue shows the reason
		}
		return
	}
	sent = head.ID
	s.setDelivered(head.ID, true)
	// This send started a turn; block the enqueue fast-path until a real
	// idle edge or a newer completed assistant message confirms it finished.
	s.markDrained(key, latest.messageID, latest.createdAt)
	if err := s.dequeueDelivered(ctx, key, head.ID); err != nil {
		log.WithError(err).WithFields(log.Fields{"platform": key.Platform, "session_id": sessionID, "message_id": head.ID}).Warn("queuesvc: dequeuing sent message")
	}
	return sent
}

func (s *Service) setUnconfirmed(id, reason string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.unconfirmed[id] = reason
}

// blockUnconfirmed sets the row aside and forgets it, or keeps it from being
// sent until that succeeds.
func (s *Service) blockUnconfirmed(ctx context.Context, id, reason string) error {
	if err := s.store.BlockQueuedMessage(ctx, id, reason); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.unconfirmed, id)
	return nil
}

// unsentHead returns the oldest message still to be sent. A head that was
// delivered but could not be deleted only has its delete retried, and one the
// agent may have only has its setting aside retried.
func (s *Service) unsentHead(ctx context.Context, key sessionKey) (*state.QueuedMessage, error) {
	for {
		head, err := s.store.HeadQueuedMessage(ctx, key.Platform, key.SessionID)
		if err != nil || head == nil {
			return head, err
		}
		s.mu.Lock()
		reason, unconfirmed := s.unconfirmed[head.ID]
		s.mu.Unlock()
		if unconfirmed {
			if err := s.blockUnconfirmed(ctx, head.ID, reason); err != nil {
				return nil, fmt.Errorf("setting aside unconfirmed message %s: %w", head.ID, err)
			}
			s.fireNotify(ctx, key)
			continue
		}
		if !s.isDelivered(head.ID) {
			return head, nil
		}
		if err := s.dequeueDelivered(ctx, key, head.ID); err != nil {
			return nil, fmt.Errorf("dequeuing delivered message %s: %w", head.ID, err)
		}
	}
}

// userHead returns the oldest message the user queued.
func (s *Service) userHead(ctx context.Context, key sessionKey) (*state.QueuedMessage, error) {
	rows, err := s.store.ListQueuedMessages(ctx, key.Platform, key.SessionID)
	if err != nil {
		return nil, err
	}
	for i := range rows {
		s.mu.Lock()
		_, unconfirmed := s.unconfirmed[rows[i].ID]
		s.mu.Unlock()
		if !rows[i].Blocked && !state.IsAgentQueued(rows[i].QueuedBy) && !unconfirmed && !s.isDelivered(rows[i].ID) {
			return &rows[i], nil
		}
	}
	return nil, nil
}

func (s *Service) dequeueDelivered(ctx context.Context, key sessionKey, id string) error {
	if _, err := s.store.DeleteQueuedMessage(ctx, id); err != nil {
		return err
	}
	s.setDelivered(id, false)
	s.fireNotify(ctx, key)
	return nil
}
