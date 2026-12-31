// Package queuesvc owns the follow-up message queue: prompts the user
// explicitly defers (Ctrl/Cmd+Enter in the composer) are appended here
// and drained one at a time on each session.idle edge. The queue lives
// server-side (in state.db) so it is shared across every connected
// client and survives a client moving machines — #58.
//
// A plain Enter send never reaches this package: it goes straight to the
// platform, mid-turn included, so the running turn picks it up instead of
// the user waiting out the whole turn.
//
// Design (race-free by construction):
//   - Enqueue is unconditional: SendMessage always appends. There is no
//     "is it busy?" check at enqueue time, so there is no check-then-act
//     race.
//   - Flush is the only authoritative gate. It drains the queue head
//     while the session is idle and stops the moment it goes busy. Sends
//     are serialized per-session by a lock, so a Flush triggered by
//     enqueue and one triggered by a session.idle event can never
//     double-send the same head.
package queuesvc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"

	log "github.com/sirupsen/logrus"

	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/state"
)

// Store is the consumer-side subset of *state.DB the queue needs.
type Store interface {
	EnqueueMessage(ctx context.Context, m state.QueuedMessage) error
	CountQueuedMessages(ctx context.Context, platform, sessionID string) (int, error)
	HeadQueuedMessage(ctx context.Context, platform, sessionID string) (*state.QueuedMessage, error)
	ListQueuedMessages(ctx context.Context, platform, sessionID string) ([]state.QueuedMessage, error)
	ListQueuedMessagesAnyPlatform(ctx context.Context, sessionID string) ([]state.QueuedMessage, error)
	DeleteQueuedMessage(ctx context.Context, id string) (bool, error)
	MoveQueuedMessage(ctx context.Context, id string, direction int) (bool, error)
	GetQueuedMessageSession(ctx context.Context, id string) (platform, sessionID string, ok bool, err error)
	SessionsWithQueuedMessages(ctx context.Context) ([]state.QueuedSession, error)
	RecordQueuedMessageFailure(ctx context.Context, id, reason string) (bool, error)
	// BlockQueuedMessage sets a message aside at once, without further attempts.
	BlockQueuedMessage(ctx context.Context, id, reason string) error
}

// Sender forwards a queued message to the owning platform. The server
// wires this to sessionsvc's direct-send path (bypassing the queue so we
// don't re-enqueue what we're draining).
type Sender interface {
	SendNow(ctx context.Context, platformID string, req platforms.SendMessageRequest) error
}

// SendPreparer separates cancellable owner reads from admitted mutation.
// Senders without discovery reads can keep implementing Sender alone.
type SendPreparer interface {
	PrepareSend(context.Context, string, platforms.SendMessageRequest) (func(context.Context) error, error)
}

// StatusInferer reports whether a session's turn is still running. Used
// only at flush time (the authoritative gate).
type StatusInferer interface {
	TurnRunning(ctx context.Context, platform, sessionID string) (running, ok bool)
}

// sessionKey is a session's full identity: the same bare session id can
// exist on several machines (a local `opencode/s1` and a remote
// `r-A:opencode/s1`), so every map in this package is keyed by the pair.
// Keying by the bare id let one machine's idle edge drain — or suppress —
// another machine's queue.
type sessionKey struct {
	Platform  string
	SessionID string
}

// Service manages the follow-up queue.
type Service struct {
	store          Store
	sender         Sender
	status         StatusInferer
	notify         func(context.Context, string, string) // optional; broadcast queue.updated
	beginAdmission func(context.Context, string) (func(), error)
	startBlocked   func(context.Context, string) bool
	deliveryFence  func(context.Context, string, string) (func(), error)
	switchSend     SwitchSender
	reason         func(error) string // optional; what the queue may show about a failed send

	// One lock per session serializes flush drains so an enqueue-driven
	// flush and an idle-driven flush cannot pop the same head twice.
	mu    sync.Mutex
	locks map[sessionKey]*sessionLock

	// drainGuards[key] records the source message visible before a queued send
	// for that session and we have NOT yet seen a real session.idle edge.
	// It gates the enqueue fast-path so a burst of enqueues can't chain
	// multiple sends into one turn just because the status poll blips to
	// idle (the last message being a user message reads as idle). A genuine
	// session.idle or a newer completed assistant message clears it. Guarded by mu.
	drainGuards    map[sessionKey]drainGuard
	nextGeneration uint64

	// delivered holds the IDs of sent messages whose rows are not deleted yet,
	// so a failed delete can never send them again. Guarded by mu. Only a drain
	// clears an entry, under the session lock: another drain may hold a copy of
	// the row Remove just deleted. It does not survive a restart.
	delivered map[string]struct{}
	// unconfirmed maps messages the agent may have, whose rows are not set
	// aside yet, to the reason to show.
	unconfirmed map[string]string
}

type completionInferer interface {
	LatestMessageState(ctx context.Context, platform, sessionID string) (messageID string, createdAt int64, running, completed, ok bool)
}

// externalReader reports a session that only the user may continue
// (platforms.SessionLifecycle.External).
type externalReader interface {
	External(ctx context.Context, platform, sessionID string) bool
}

type drainGuard struct {
	generation uint64
	messageID  string
	createdAt  int64
}

type sessionLock struct {
	held chan struct{} // holds one token while locked
	refs int
}

// New builds a queue service. notify may be nil.
func New(store Store, sender Sender, status StatusInferer, notify func(context.Context, string, string)) *Service {
	return &Service{
		store:       store,
		sender:      sender,
		status:      status,
		notify:      notify,
		locks:       map[sessionKey]*sessionLock{},
		drainGuards: map[sessionKey]drainGuard{},
		delivered:   map[string]struct{}{},
		unconfirmed: map[string]string{},
	}
}

func (s *Service) setDelivered(id string, delivered bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if delivered {
		s.delivered[id] = struct{}{}
	} else {
		delete(s.delivered, id)
	}
}

func (s *Service) isDelivered(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.delivered[id]
	return ok
}

func (s *Service) markDrained(key sessionKey, messageID string, createdAt int64) {
	s.mu.Lock()
	s.nextGeneration++
	s.drainGuards[key] = drainGuard{generation: s.nextGeneration, messageID: messageID, createdAt: createdAt}
	s.mu.Unlock()
}

func (s *Service) currentDrainGuard(key sessionKey) (drainGuard, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	guard, ok := s.drainGuards[key]
	return guard, ok
}

func (s *Service) clearDrainedSinceIdle(key sessionKey) {
	s.mu.Lock()
	delete(s.drainGuards, key)
	s.mu.Unlock()
}

func (s *Service) lockFor(key sessionKey) func() {
	unlock, _ := s.lockForContext(context.Background(), key)
	return unlock
}

// lockForContext is lockFor for callers that may give up while a delivery
// holds the lock. An error means the lock was not taken.
func (s *Service) lockForContext(ctx context.Context, key sessionKey) (func(), error) {
	s.mu.Lock()
	m, ok := s.locks[key]
	if !ok {
		m = &sessionLock{held: make(chan struct{}, 1)}
		s.locks[key] = m
	}
	m.refs++
	s.mu.Unlock()

	release := func() {
		s.mu.Lock()
		m.refs--
		if m.refs == 0 && s.locks[key] == m {
			delete(s.locks, key)
		}
		s.mu.Unlock()
	}
	select {
	case m.held <- struct{}{}:
	case <-ctx.Done():
		release()
		return nil, ctx.Err()
	}
	return func() {
		<-m.held
		release()
	}, nil
}

// ErrEmptyMessage is returned by Enqueue when a message has neither text
// nor images. Transports map it to a 400 (same shape sessionsvc uses).
var ErrEmptyMessage = errors.New("message or images required")

// ErrModelPlatform is returned by Enqueue when the message's model reference
// names a platform other than the session's. Transports map it to a 400.
var ErrModelPlatform = errors.New("model does not belong to the session's platform")

var ErrSelectionConflict = errors.New("preserved selections cannot be overridden")

// Enqueue appends a message to the session's queue.
//
// forceQueue is the caller's authoritative "hold this" signal — the
// user's Ctrl/Cmd+Enter gesture, or an internal scheduled-prompt deferral.
// When true, the message is HELD: it is never drained
// here and waits for the next session.idle edge. It is deliberately NOT
// derived from inferred status, which reads the lagging DB and can wrongly
// report idle mid-turn (#58).
//
// When forceQueue is false the fast path may drain it now:
// only if it is the sole queued message AND nothing has drained since the
// last idle edge. That "first item only" rule keeps a busy session's
// queue intact even if the status poll blips to idle. A genuine
// session.idle (via Flush) drains a backlog.
func (s *Service) Enqueue(ctx context.Context, platformID string, forceQueue bool, req platforms.SendMessageRequest) error {
	_, err := s.EnqueueFrom(ctx, "", platformID, forceQueue, req)
	return err
}

// EnqueueFrom is Enqueue for a sender whose provenance is recorded with the
// message (state.QueuedMessage.QueuedBy). The receipt says what happened to it.
func (s *Service) EnqueueFrom(ctx context.Context, queuedBy, platformID string, forceQueue bool, req platforms.SendMessageRequest) (Receipt, error) {
	if s.beginAdmission != nil {
		finish, err := s.beginAdmission(ctx, platformID)
		if err != nil {
			return Receipt{}, err
		}
		defer finish()
	}
	if req.Message == "" && len(req.Images) == 0 {
		return Receipt{}, ErrEmptyMessage
	}
	if req.PreserveSelections && (req.Model != "" || req.Agent != "" || req.Reasoning != "") {
		return Receipt{}, ErrSelectionConflict
	}
	// A model for another platform can never be sent; refuse it now rather
	// than hold a message whose every drain attempt fails.
	if _, err := platforms.ModelFor(platforms.ID(platformID).Base(), req.Model); err != nil {
		return Receipt{}, fmt.Errorf("%w: %w", ErrModelPlatform, err)
	}
	m := state.QueuedMessage{
		ID:                 newID(),
		Platform:           platformID,
		SessionID:          req.SessionID,
		Text:               req.Message,
		ImagesJSON:         encodeImages(req.Images),
		Model:              req.Model,
		Agent:              req.Agent,
		Reasoning:          req.Reasoning,
		PreserveSelections: req.PreserveSelections,
		ExpandAsides:       req.ExpandAsides,
		QueuedBy:           queuedBy,
		CreatedAt:          nowMillis(),
	}

	receipt := Receipt{ID: m.ID}
	key := sessionKey{Platform: platformID, SessionID: req.SessionID}
	unlock := s.lockFor(key)
	defer unlock()

	existing, err := s.store.CountQueuedMessages(ctx, platformID, req.SessionID)
	if err != nil {
		return Receipt{}, err
	}
	if err := s.store.EnqueueMessage(ctx, m); err != nil {
		return Receipt{}, err
	}
	// The caller asked to hold the message. Do NOT mark
	// drained here — nothing has been sent yet. Marking drained would
	// disarm the Sweep backstop, so a forceQueue message whose
	// session.idle edge never arrives (watcher disconnected, edge not
	// emitted) would be stranded forever with no send and no idle edge to
	// clear the guard. The busy gate in drainHead (trustIdle=false) is
	// what keeps Sweep from sending into a still-running turn; the guard
	// is only set once a message is actually sent (in drainHead).
	if forceQueue {
		s.fireNotify(ctx, key)
		return receipt, nil
	}
	s.fireNotify(ctx, key)

	// Idle send fast path — see doc comment.
	if _, guarded := s.currentDrainGuard(key); existing == 0 && !guarded {
		receipt.Sent = s.drainHead(ctx, key, false, nil) == m.ID
	}
	return receipt, nil
}

// Sweep drains one message from every session whose queue is non-empty
// and whose turn is currently idle. It is the self-healing safety net for
// backlogs that never received a session.idle edge — rows stranded before
// a fix, or an edge lost because ocman wasn't connected to the instance
// when it fired. Unlike Flush it does NOT trust an authoritative idle edge
// (there is none), so it gates on the session's reported status
// (trustIdle=false): a session that reads busy is left for the next sweep
// or its real idle edge.
//
// One message per session per sweep, matching the one-follow-up-per-turn
// contract: draining the head starts a turn, and the next sweep (or idle
// edge) drains the next.
func (s *Service) Sweep(ctx context.Context) {
	sessions, err := s.store.SessionsWithQueuedMessages(ctx)
	if err != nil {
		log.WithError(err).Warn("queuesvc: sweep listing sessions")
		return
	}
	for _, q := range sessions {
		if ctx.Err() != nil {
			return
		}
		// Honor the same status-blip guard as the enqueue fast-path: once a
		// message has drained, don't chain another into the same turn just
		// because the status poll blips to idle. A newer completed assistant
		// message proves the prior turn ended even if its idle edge was missed.
		key := sessionKey{Platform: q.Platform, SessionID: q.SessionID}
		guard, guarded := s.currentDrainGuard(key)
		// Read lifecycle only after acquiring the queue lock: a direct send
		// may start a turn while Sweep waits, without changing this guard.
		unlock := s.lockFor(key)
		current, stillGuarded := s.currentDrainGuard(key)
		if guarded != stillGuarded || (guarded && current.generation != guard.generation) {
			unlock()
			continue
		}
		var prior *completionState
		if guarded {
			completion, supported := s.status.(completionInferer)
			if !supported {
				unlock()
				continue
			}
			prior = &completionState{}
			prior.messageID, prior.createdAt, prior.running, prior.completed, prior.ok = completion.LatestMessageState(ctx, q.Platform, q.SessionID)
			if !prior.ok || !prior.completed || prior.messageID == "" || prior.createdAt <= guard.createdAt || prior.messageID == guard.messageID {
				unlock()
				continue
			}
		}
		current, stillGuarded = s.currentDrainGuard(key)
		if guarded != stillGuarded || (guarded && current.generation != guard.generation) {
			unlock()
			continue
		}
		if stillGuarded {
			s.clearDrainedSinceIdle(key)
		}
		s.drainHead(ctx, key, false, prior)
		unlock()
	}
}

// List returns a session's pending follow-up queue, oldest first.
func (s *Service) List(ctx context.Context, platformID, sessionID string) ([]state.QueuedMessage, error) {
	return s.store.ListQueuedMessages(ctx, platformID, sessionID)
}

// ListAnyPlatform is the one deliberate cross-platform read: the queue
// list endpoint's `platform` query parameter is optional, so an older
// client (or a deep link) can ask for a session's queue without naming its
// owner. It is read-only and never feeds a drain — every mutating path
// resolves the full (platform, sessionID) identity first.
func (s *Service) ListAnyPlatform(ctx context.Context, sessionID string) ([]state.QueuedMessage, error) {
	return s.store.ListQueuedMessagesAnyPlatform(ctx, sessionID)
}

// Remove deletes a queued message by id, but only if it belongs to the
// given session (so one session can't mutate another's queue). Returns
// whether a row was removed.
func (s *Service) Remove(ctx context.Context, sessionID, id string, scope ...string) (bool, error) {
	platform, owner, ok, err := s.store.GetQueuedMessageSession(ctx, id)
	if err != nil {
		return false, err
	}
	if !ok || owner != sessionID {
		return false, nil
	}
	if len(scope) > 0 && scope[0] != "" && platform != scope[0] {
		return false, nil
	}
	removed, err := s.store.DeleteQueuedMessage(ctx, id)
	if err != nil {
		return false, err
	}
	if removed {
		// The row's own platform is authoritative: the caller only knows
		// the bare session id, which several machines can share.
		s.fireNotify(ctx, sessionKey{Platform: platform, SessionID: sessionID})
	}
	return removed, nil
}

// Move reorders a queued message within its session by swapping it with
// the adjacent message in the given direction (-1 up, +1 down), only if
// the message belongs to the given session. Returns whether a swap
// happened (false at a boundary or on a mismatch).
func (s *Service) Move(ctx context.Context, sessionID, id string, direction int, scope ...string) (bool, error) {
	platform, owner, ok, err := s.store.GetQueuedMessageSession(ctx, id)
	if err != nil {
		return false, err
	}
	if !ok || owner != sessionID {
		return false, nil
	}
	if len(scope) > 0 && scope[0] != "" && platform != scope[0] {
		return false, nil
	}
	moved, err := s.store.MoveQueuedMessage(ctx, id, direction)
	if err != nil {
		return false, err
	}
	if moved {
		s.fireNotify(ctx, sessionKey{Platform: platform, SessionID: sessionID})
	}
	return moved, nil
}

func (s *Service) fireNotify(ctx context.Context, key sessionKey) {
	if s.notify != nil {
		s.notify(ctx, key.Platform, key.SessionID)
	}
}

func encodeImages(imgs []platforms.ImageAttachment) string {
	if len(imgs) == 0 {
		return ""
	}
	b, err := json.Marshal(imgs)
	if err != nil {
		return ""
	}
	return string(b)
}

func decodeImages(s string) []platforms.ImageAttachment {
	if s == "" {
		return nil
	}
	var imgs []platforms.ImageAttachment
	if err := json.Unmarshal([]byte(s), &imgs); err != nil {
		return nil
	}
	return imgs
}
