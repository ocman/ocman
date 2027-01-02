package pluginsmod

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"time"

	log "github.com/sirupsen/logrus"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/platforms/identity"
	plugins "github.com/ocman/ocman/sdk/protocol"
)

// sessionOutboxPrefix namespaces the wire operation id derived from a row's
// immutable id. The id is stable across retries, which is what lets a plugin
// recognize a repeat and not act on the turn twice.
const sessionOutboxPrefix = "sess-out:"

func sessionOutboxOperation(id int64) string {
	return sessionOutboxPrefix + strconv.FormatInt(id, 10)
}

func (m *Module) newSessionOutbox() *outbox[PluginSessionCompletion] {
	return &outbox[PluginSessionCompletion]{
		name: "session",
		page: func(ctx context.Context, after int64, limit int, now int64) ([]PluginSessionCompletion, error) {
			if m.plugins == nil {
				return nil, nil
			}
			return m.plugins.sessionCompletionPage(ctx, after, limit, now, true)
		},
		row: func(c PluginSessionCompletion) (int64, string, int64) {
			return c.ID, c.PluginID, c.nextAttemptAt
		},
		skip:    func(c PluginSessionCompletion) bool { return identity.IsPendingReference(c.SessionID) },
		allowed: m.sessionDeliveryAllowed,
		enqueue: func(c PluginSessionCompletion) { m.sessionDeliveryWorker().Enqueue(c) },
		prune: func(ctx context.Context) error {
			return m.plugins.PrunePluginSessionOutbox(ctx)
		},
		pruneFailed: "pruning delivered session completions",
		wake:        make(chan struct{}, 1),
		recoverWake: make(chan struct{}, 1),
	}
}

// ReplyToSession records the session's completed assistant turn for delivery to
// the plugin that started it. Sessions with no plugin are ignored. The mapping
// is read from the database, so a turn that completes after a restart still
// finds its recipient. The turn is appended to the durable outbox rather than
// posted directly: a disconnect, a plugin crash or a host restart replays the
// delivery instead of losing a completed turn.
func (m *Module) ReplyToSession(ctx context.Context, platformID, sessionID string) {
	if m.replyToSession(ctx, platformID, sessionID) {
		m.retryCompletedTurn("session", platformID, sessionID, m.replyToSession)
	}
}

// replyToSession is one ReplyToSession attempt. It reports whether stored
// history still trails a turn the live lifecycle reports finished.
func (m *Module) replyToSession(ctx context.Context, platformID, sessionID string) bool {
	check, _ := m.checkSessionCompletion(ctx, platformID, sessionID)
	return check.behind
}

// errSessionAdapterUnavailable reports a linked session whose owner cannot be
// reached, such as a disconnected remote; a later check may succeed.
var errSessionAdapterUnavailable = errors.New("session adapter unavailable")

// sessionCheck is the outcome of one completion check.
type sessionCheck struct {
	// session is the conversation's active execution, which the check read.
	session string
	// behind reports stored history that still trails a finished turn.
	behind bool
	// running reports a turn the provider does not show as ended. That can be a
	// stale status, which clears without an idle edge or a stored change.
	running bool
	// settled reports an ended turn with nothing left to record: until the
	// session's stored state changes, another check would find the same.
	settled bool
}

// checkSessionCompletion is replyToSession that also returns why a check could
// not finish, so reconciliation can retry exactly the sessions it failed.
func (m *Module) checkSessionCompletion(ctx context.Context, platformID, sessionID string) (check sessionCheck, err error) {
	if m.store == nil || sessionID == "" {
		return check, nil
	}
	b, err := m.binding(ctx, platformID, sessionID)
	if err != nil {
		return check, err
	}
	check.session = b.Session
	pluginID, linked, err := m.plugins.GetPluginSessionPlugin(ctx, b.PublicPlatform, b.PublicSession)
	if err != nil || !linked {
		return check, err
	}
	platformID, sessionID = b.Platform, b.Session
	adapter, ok := m.deps.Adapter(ctx, platformID, sessionID)
	if !ok {
		return check, errSessionAdapterUnavailable
	}
	want, ready, recorded, err := m.sessionCompletionAlreadyRecorded(ctx, adapter, pluginID, sessionID)
	if err != nil {
		log.WithError(err).WithField("session_id", sessionID).Warn("checking session completion receipt")
		return check, err
	} else if !ready || recorded {
		check.running, check.settled = !ready, ready
		return check, nil
	}
	detail, behind, err := readCompletedTurn(ctx, adapter, sessionID, want)
	if err != nil || detail == nil {
		log.WithError(err).WithField("session_id", sessionID).Warn("reading completed turn for session delivery")
		if err == nil {
			err = errors.New("completed turn unavailable")
		}
		return check, err
	}
	// A trailing transcript is still read: it may hold an unrecorded earlier
	// turn. Only the retry decision depends on behind.
	messageID, text := db.LatestAssistantTextVerbatim(detail.Messages, detail.Parts)
	check.behind = behind
	if behind && messageID == want {
		return check, nil // the stored reply is still its streamed prefix
	}
	trailing := behind
	check.behind = behind || replyMissing(detail)
	// A session.changed event can arrive before session.idle. It is a recovery
	// path for a missed idle edge, never permission to publish a partial turn.
	if detail.Session == nil || !conversationReplyReady(detail.Session.Status) {
		check.running = true
		return check, nil
	}
	reply := endedTurn{sessionTurn: sessionTurn{text: text}}
	for _, message := range detail.Messages {
		if message.ID == messageID {
			reply.message = message
		}
	}
	if messageID != "" && m.deps.Continuation != nil {
		var continues bool
		continues, reply.quota = m.deps.Continuation(ctx, platformID, sessionID, reply.message)
		if continues {
			// Another model is taking the turn over: neither its partial text nor
			// its failure is the outcome, and the run still needs its tools.
			check.behind = true
			return check, nil
		}
	}
	turns := []endedTurn{reply}
	if !trailing { // otherwise the error belongs to a message not stored yet
		turns = m.endedTurns(ctx, platformID, sessionID, detail, reply)
	}
	superseded, err := m.replySuperseded(ctx, adapter, pluginID, sessionID, detail, messageID)
	if err != nil {
		return check, err
	}
	for _, turn := range turns {
		if superseded && turn.message.ID == messageID {
			continue
		}
		if turn.failure != "" {
			if turn.message.ID == detail.Messages[len(detail.Messages)-1].ID {
				check.behind = false
			}
			// A failed turn can leave text the protocol rejects.
			if (plugins.SessionCompleted{SessionID: "s", Text: turn.text}).Validate() != nil {
				turn.text = ""
			}
		}
		if !m.deliverable(ctx, pluginID, detail, turn) {
			continue
		}
		if err := m.recordSessionTurn(ctx, adapter, b, pluginID, detail, turn); err != nil {
			return check, err
		}
	}
	check.settled = !check.behind
	return check, nil
}

// recordSessionTurn ends the session's tools and appends one turn for delivery.
// The message ID keys the append, so a repeated idle edge for the same
// completed turn adds no second delivery.
func (m *Module) recordSessionTurn(ctx context.Context, adapter platforms.Platform, b SessionBinding, pluginID string, detail *platforms.SessionDetail, turn endedTurn) error {
	m.revokeSessionTools(b.Platform, b.Session)
	if detail.TotalMessages <= len(detail.Messages) {
		turn.usage = completedUsage(detail.Messages, turn.message.ID)
	}
	prefix, err := pluginSessionReference(ctx, adapter, b.Session)
	if err != nil {
		return err
	}
	delivery, err := m.plugins.appendSessionTurn(ctx, pluginID, b.PublicPlatform, b.PublicSession, prefix+":"+turn.message.ID, turn.sessionTurn)
	if err != nil {
		log.WithError(err).WithFields(log.Fields{"plugin_id": pluginID, "session_id": b.Session}).
			Error("recording completed session turn for delivery")
		return err
	}
	if delivery != 0 {
		m.stopSessionPreview(b.PublicPlatform, b.PublicSession)
		m.sessionOutbox.kick()
	}
	return nil
}

// replyMissing reports a settled turn whose newest stored message is not its
// reply. A turn of under a second can go idle before either the lifecycle or the
// transcript holds the reply, and no later edge follows. A failed turn may never
// have one.
func replyMissing(detail *platforms.SessionDetail) bool {
	if detail.Session == nil || !conversationReplyReady(detail.Session.Status) || detail.Session.Status == db.StatusError {
		return false
	}
	if len(detail.Messages) == 0 {
		return true
	}
	var data db.MessageData
	return json.Unmarshal(detail.Messages[len(detail.Messages)-1].Data, &data) == nil && data.Role == "user"
}

// sessionCompletionAlreadyRecorded reads only lifecycle and the durable receipt
// before fetching a transcript, mirroring the conversation check. want is the
// live finished turn's message ID, or empty when the lifecycle names none. ready
// is false while a turn is still running.
func (m *Module) sessionCompletionAlreadyRecorded(ctx context.Context, adapter platforms.Platform, pluginID, sessionID string) (want string, ready, recorded bool, err error) {
	reader, ok := adapter.(platforms.LifecycleReader)
	if !ok {
		return "", true, false, nil
	}
	lifecycle, err := reader.SessionLifecycle(ctx, sessionID)
	if errors.Is(err, platforms.ErrUnsupported) {
		return "", true, false, nil
	}
	if err != nil || lifecycle == nil {
		return "", true, false, err
	}
	if !conversationReplyReady(lifecycle.Status) {
		return "", false, false, nil
	}
	if lifecycle.LatestMessageRole != "assistant" || lifecycle.LatestMessageID == "" {
		return "", true, false, nil
	}
	prefix, err := pluginSessionReference(ctx, adapter, sessionID)
	if err != nil {
		return "", false, false, err
	}
	recorded, err = m.plugins.HasPluginSessionCompletion(ctx, pluginID, prefix+":"+lifecycle.LatestMessageID)
	return lifecycle.LatestMessageID, true, recorded, err
}

// sessionDeliveryAllowed reports whether a plugin may be delivered to right
// now. Disabling an instance or revoking its grant stops delivery at once
// without spending the completion's retry budget: the row stays pending and
// unattempted, and re-enablement wakes the pump to deliver exactly the work
// already owed. Fails closed: an unreadable registration pauses.
func (m *Module) sessionDeliveryAllowed(ctx context.Context, pluginID string) (bool, error) {
	return outboxAuthorization(m.sessionCallbackAuthorization(ctx, pluginID, plugins.SessionAllowed))
}

func (m *Module) sessionCallbackAllowed(ctx context.Context, pluginID string, allowed func(plugins.Description, []string) error) bool {
	return m.sessionCallbackAuthorization(ctx, pluginID, allowed) == nil
}

func (m *Module) sessionCallbackAuthorization(ctx context.Context, pluginID string, allowed func(plugins.Description, []string) error) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.store == nil || m.stopping {
		return plugins.ErrUnavailable
	}
	return m.store.WithPluginConversation(ctx, pluginID,
		func(d plugins.Description, grants []string, _ plugins.Config) error {
			return allowed(d, grants)
		})
}

// DeliverSessionCompletion attempts one delivery and then acknowledges or
// records the failure. Send-then-acknowledge is deliberate: a crash in that
// window replays the delivery, so the guarantee is at-least-once for the call
// and the plugin recognizes the repeat by the stable operation id.
func (m *Module) DeliverSessionCompletion(completion PluginSessionCompletion) {
	m.mu.Lock()
	ctx := m.workerCtx
	m.mu.Unlock()
	if ctx == nil {
		ctx = context.Background()
	}
	var changed bool
	defer func() { m.sessionOutbox.settled(completion.ID, changed) }()
	changed = m.deliverSessionCompletion(ctx, completion)
}

func (m *Module) deliverSessionCompletion(ctx context.Context, completion PluginSessionCompletion) bool {
	if identity.IsPendingReference(completion.SessionID) {
		return false
	}
	fields := log.Fields{"plugin_id": completion.PluginID, "delivery_id": completion.ID, "attempts": completion.Attempts}
	current, err := m.plugins.PluginSessionCompletionCurrent(ctx, completion.ID, completion.Attempts)
	if err != nil {
		log.WithError(err).WithFields(fields).Warn("checking a claimed session completion")
	}
	if !current {
		return false
	}
	if skipped, err := m.skipUndeliverableFailure(ctx, completion); err != nil {
		log.WithError(err).WithFields(fields).Warn("settling a failed turn the plugin cannot receive")
		return false
	} else if skipped {
		log.WithFields(fields).Info("skipped a failed turn: the plugin declares a session version without errors")
		return true
	}
	wireID, err := m.pluginWireSession(ctx, completion.PlatformID, completion.SessionID)
	if err != nil {
		return false // No broker delivery was attempted.
	}
	err = m.completePluginSession(ctx, completion, wireID)
	// Settle an admitted attempt durably even if shutdown cancelled the call.
	writeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err == nil {
		if ack := m.plugins.AckPluginSessionCompletion(writeCtx, completion.ID); ack != nil {
			log.WithError(ack).WithFields(fields).Warn("acknowledging a delivered session completion")
			return false
		}
		return true
	}
	dead, failErr := m.plugins.FailPluginSessionCompletion(writeCtx, completion.ID,
		conversationFailureReason(err), outboxRetryDelay(completion.Attempts), outboxMaxAttempts)
	if failErr != nil {
		log.WithError(failErr).WithFields(fields).Warn("recording a failed session completion")
		return false
	}
	if dead {
		log.WithError(err).WithFields(fields).Error("session completion exhausted its retries")
		return true
	}
	log.WithError(err).WithFields(fields).Warn("retrying session completion delivery")
	return true
}

const (
	// recentSessionWindow bounds the frequent sweep to sessions linked or
	// given a receipt this recently.
	recentSessionWindow = 24 * time.Hour
	// fullSessionSweepInterval caps how long a missed idle edge on an older
	// session waits for recovery when its stored state does not change. The
	// first sweep after start is always full.
	fullSessionSweepInterval = 6 * time.Hour
	// maxSessionFastRetries is how many consecutive sweeps an unfinished
	// session is carried into before it waits for the next full sweep, so a
	// link whose owner is gone does not stay on the frequent path.
	maxSessionFastRetries = 3
)
