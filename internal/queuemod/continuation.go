package queuemod

import (
	"context"
	"encoding/json"
	"time"

	"github.com/ocman/ocman/internal/db"
)

// continuationGrace bounds two short gaps in which a stored failure is not the
// session's last word: before its idle edge is handled, and between an accepted
// continuation prompt and the status turning busy. A lost edge or a prompt that
// never starts therefore delays the failure instead of hiding it.
const continuationGrace = 30 * time.Second

// continuation is what follows the turn that ended with messageID. A settled
// one with a past deadline means nothing follows.
type continuation struct {
	messageID string
	pending   bool // the idle edge's flush has not decided yet
	until     time.Time
}

// Continues reports whether ocman is moving the session to another model after
// the turn that ended with message, so that turn must not be reported as final.
func (s *Module) Continues(ctx context.Context, platformID, sessionID string, message db.Message) bool {
	key := fallKey(platformID, sessionID)
	if c, ok := s.continuation(key, message.ID); ok {
		return c.holds()
	}
	var data assistantMessage
	_ = json.Unmarshal(message.Data, &data)
	if _, parked := s.fallAborted.Load(key); !parked && !data.quotaFailed() {
		return false
	}
	if s.d.Sessions == nil || s.d.Sessions() == nil {
		return false
	}
	if model, _, ok := s.d.Sessions().Fallthrough(ctx, platformID, sessionID); !ok || model == "" {
		return false
	}
	// The idle edge has not been handled yet; it replaces this entry.
	s.continuationMu.Lock()
	defer s.continuationMu.Unlock()
	c, ok := s.continuations[key]
	if !ok || c.messageID != message.ID {
		c = continuation{messageID: message.ID, until: time.Now().Add(continuationGrace)}
		s.setContinuationLocked(key, c)
	}
	return c.holds()
}

func (c continuation) holds() bool { return c.pending || time.Now().Before(c.until) }

func (s *Module) continuation(key, messageID string) (continuation, bool) {
	s.continuationMu.Lock()
	defer s.continuationMu.Unlock()
	c, ok := s.continuations[key]
	return c, ok && c.messageID == messageID
}

func (s *Module) setContinuationLocked(key string, c continuation) {
	if s.continuations == nil {
		s.continuations = map[string]continuation{}
	}
	s.continuations[key] = c
}

// expectContinuation records an idle edge before its flush is admitted, so no
// later reader sees the failure without knowing a decision is pending.
func (s *Module) expectContinuation(platformID, sessionID, messageID, cooled string) {
	key := fallKey(platformID, sessionID)
	s.continuationMu.Lock()
	defer s.continuationMu.Unlock()
	if cooled == "" {
		delete(s.continuations, key)
		return
	}
	s.setContinuationLocked(key, continuation{messageID: messageID, pending: true})
}

// settleContinuation runs one flush's continuation and reports whether it
// handled the idle edge. An outcome that sent nothing, including a panic,
// leaves the failure final.
func (s *Module) settleContinuation(ctx context.Context, item queueFlush) bool {
	var handled, sent bool
	defer func() {
		key := fallKey(item.platformID, item.sessionID)
		s.continuationMu.Lock()
		defer s.continuationMu.Unlock()
		// A newer idle edge may already have replaced this turn's entry.
		if c, ok := s.continuations[key]; ok && c.pending && c.messageID == item.messageID {
			c.pending = false
			if sent {
				c.until = time.Now().Add(continuationGrace)
			}
			s.continuations[key] = c
		}
	}()
	handled, sent = s.continueSession(ctx, item.platformID, item.sessionID, item.cooled)
	return handled
}
