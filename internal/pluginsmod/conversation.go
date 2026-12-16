package pluginsmod

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"

	log "github.com/sirupsen/logrus"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/module"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/state"
	"github.com/ocman/ocman/internal/worker"
	plugins "github.com/ocman/ocman/sdk/protocol"
)

// conversationFetchLimit bounds the messages read to extract one completed
// reply. Only the newest assistant message is used.
const conversationFetchLimit = 20

// conversationInboundPrefix namespaces inbound delivery receipts in the shared
// plugin operation table, so a message's event id can never collide with an
// outbound reply's key.
const conversationInboundPrefix = "conv-in:"

type conversationJob struct {
	ctx      context.Context
	pluginID string
	event    plugins.Event
}

// Conversations is the grant-scoped seam between a conversation plugin and
// ocman's session orchestration. It is the only path a plugin has to a session.
func (m *Module) Conversations() *plugins.ConversationBroker {
	m.conversationOnce.Do(m.buildConversations)
	return m.conversationBroker
}

func (m *Module) conversationWorker() *worker.Worker[conversationJob] {
	m.conversationOnce.Do(m.buildConversations)
	return m.conversationJobs
}

func (m *Module) buildConversations() {
	m.conversationBroker = plugins.NewConversationBroker(
		func(ctx context.Context, id string, use func(plugins.Description, []string, plugins.Config) error) error {
			// Lock order matches actions: module lifecycle (mu), then durable state.
			m.mu.Lock()
			defer m.mu.Unlock()
			if m.store == nil {
				return plugins.ErrUnavailable
			}
			// No pluginScopeAllowed check: conversation.v1 has no remote
			// projection, so every delivery is already owner-local.
			return m.store.WithPluginConversation(ctx, id, use)
		},
		m.startConversation,
		func(ctx context.Context, id string, call plugins.Call) (<-chan plugins.Reply, error) {
			// The authorization callback holds mu through admission.
			p := m.processes[id]
			if p == nil {
				return nil, plugins.ErrUnavailable
			}
			// No operation reservation here, unlike actions: the durable outbox
			// row is this call's receipt, and it has to survive being retried.
			// Reserving would turn the second attempt of an undelivered reply
			// into a permanent conflict.
			return p.Call(ctx, call)
		})
	// Serial per plugin (so one thread cannot fork two sessions) but unbounded,
	// so a slow turn start never starves the supervisor's event channel — an
	// unread event flood fails the plugin process.
	m.conversationJobs = worker.NewKeyed(m.runConversationJob, func(j conversationJob) string { return j.pluginID })
	m.conversationDeliveries = worker.NewKeyed(func(d state.PluginConversationDelivery) {
		module.RunWithRecover("plugin-conversation-delivery", func() { m.deliverConversationReply(d) })
	}, state.PluginConversationDelivery.Group)
}

func (m *Module) runConversationJob(job conversationJob) {
	if err := m.Conversations().Deliver(job.ctx, job.pluginID, job.event); err != nil {
		// Host-side categories and errors only; plugin payloads are never logged.
		log.WithError(err).WithFields(log.Fields{"plugin_id": job.pluginID, "capability": job.event.Capability, "event": job.event.Name}).
			Warn("delivering plugin conversation message")
	}
}

// consumePluginEvents drains one plugin's event channel until the process
// stops. Draining is mandatory: the supervisor fails a process whose events go
// unread. ctx is captured by the caller under mu.
func (m *Module) consumePluginEvents(ctx context.Context, id string, p *plugins.Process) {
	events, requests := p.Events(), p.Requests()
	for events != nil || requests != nil {
		select {
		case <-ctx.Done():
			return
		case event, ok := <-events:
			if !ok {
				events = nil
				continue
			}
			m.conversationWorker().Enqueue(conversationJob{ctx: ctx, pluginID: id, event: event})
		case request, ok := <-requests:
			if !ok {
				requests = nil
				continue
			}
			m.sessionWorker().Enqueue(sessionJob{pluginID: id, request: request})
		}
	}
}

// startConversation creates or resumes the thread's session in the plugin's one
// approved project and delivers the normalized text as a prompt. dir comes from
// the approved configuration; a plugin can never name another directory.
func (m *Module) startConversation(ctx context.Context, pluginID string, config plugins.Config, message plugins.ConversationMessage) error {
	dir := filepath.Clean(config.Project)
	if !filepath.IsAbs(dir) {
		return &plugins.WireError{Category: plugins.ErrorPermissionDenied}
	}
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		// An unapproved or nonexistent project is a denial, not a crash.
		return &plugins.WireError{Category: plugins.ErrorPermissionDenied}
	}
	if m.store == nil {
		return plugins.ErrUnavailable
	}
	// Pressure is applied here, at the producer, and before the event receipt
	// is claimed: a full reply backlog pauses new integration work visibly
	// instead of dropping replies the host already owes. Not consuming the
	// receipt is what lets the provider's redelivery be accepted once the
	// backlog drains.
	if err := m.conversationBacklogPaused(ctx, pluginID); err != nil {
		return err
	}
	// Claim the delivery before doing any of its work. Reserve-then-act makes a
	// redelivered event at-most-once rather than at-least-once: a crash in the
	// window loses one prompt, where the other order would post a duplicate
	// prompt and a duplicate reply into a thread everyone can see. The receipt
	// is durable, so the dedup survives a restart of host and plugin alike.
	operation := conversationInboundPrefix + message.AccountID + ":" + message.EventID
	if err := m.store.ReservePluginOperation(ctx, pluginID, operation); err != nil {
		var wire *plugins.WireError
		if errors.As(err, &wire) && wire.Category == plugins.ErrorConflict {
			// A duplicate provider delivery is expected traffic, not a failure.
			log.WithFields(log.Fields{"plugin_id": pluginID}).Debug("dropping duplicate conversation delivery")
			return nil
		}
		return err
	}
	key := state.PluginConversationKey{PluginID: pluginID, AccountID: message.AccountID, ThreadID: message.ThreadID}
	err := m.deliverConversationPrompt(ctx, key, dir, config.Values, message)
	if err != nil {
		// The receipt above is already consumed, so no redelivery is coming for
		// this message: the thread would otherwise wait forever on an answer
		// that nobody is computing. Keyed on the event so a message that fails
		// twice cannot say so twice. Best-effort — the original failure is what
		// the caller acts on.
		m.appendConversationNotice(ctx, key,
			conversationNoticeOutcome+"unavailable:"+message.AccountID+":"+message.EventID,
			m.conversationNotice("unavailable", ""))
	}
	return err
}

// deliverConversationPrompt creates or resumes the thread's session and hands
// it the prompt. Split out from startConversation so every way of failing
// after the receipt was consumed reaches the same notice.
func (m *Module) deliverConversationPrompt(ctx context.Context, key state.PluginConversationKey, dir string, values map[string]json.RawMessage, message plugins.ConversationMessage) error {
	var agent, model string
	_ = json.Unmarshal(values["agent"], &agent)
	_ = json.Unmarshal(values["model"], &model)
	linked, resumed, err := m.store.GetPluginConversation(ctx, key)
	if err != nil {
		return err
	}
	if !resumed {
		var platform string
		if raw := values["platform"]; len(raw) != 0 {
			if err := json.Unmarshal(raw, &platform); err != nil {
				return plugins.ErrInvalidMessage
			}
		}
		if linked, err = m.createConversationSession(ctx, key, dir, platform, model); err != nil {
			return err
		}
	}
	// Queue rather than send: an external message must never interleave into a
	// running turn the way a composer Enter deliberately does, because nobody in
	// the thread can see that a turn is in flight. forceQueue stays false so an
	// idle session still answers immediately; the queue's own busy gate holds it
	// for the next session.idle edge otherwise, preserving arrival order. A
	// mapped session that can no longer be sent to is set aside by the queue
	// after repeated failures, with a queue.updated broadcast.
	return m.deps.Enqueue(ctx, linked.PlatformID,
		false, platforms.SendMessageRequest{SessionID: linked.SessionID, Message: message.Text, Agent: agent, Model: model})
}

// createConversationSession launches the project's instance, creates the
// session and claims the mapping. Losing the claim is not an error: the winner's
// session is authoritative and this one is abandoned, so a concurrent first
// message can never leave the conversation with two mapped sessions.
func (m *Module) createConversationSession(ctx context.Context, key state.PluginConversationKey, dir, requested, model string) (state.PluginConversationSession, error) {
	// The owner is this machine, explicitly. A conversation plugin's binary,
	// provider credentials, configuration and approved project are all
	// owner-local, and dir was just validated on this filesystem. Inferring the
	// owner instead (Router.ForDir) would consult the project inventory, which
	// can hand the session to another machine that happens to claim the path —
	// and whose permissive fallback silently degrades a disconnected remote
	// back to the hub, running the conversation somewhere nobody approved it.
	host := m.deps.Local()
	platformID, base, err := m.deps.CreatePlatform(ctx, host, requested, model)
	if err != nil {
		return state.PluginConversationSession{}, err
	}
	if _, ok := m.deps.Platform(platformID); !ok {
		return state.PluginConversationSession{}, plugins.ErrUnavailable
	}
	ensured, err := host.EnsureRuntime(ctx, base, dir)
	if err != nil {
		return state.PluginConversationSession{}, err
	}
	// Owner-local by construction, so the platform is never remote-qualified.
	created, err := m.deps.Sessions.Create(ctx, platformID, platforms.CreateSessionRequest{Directory: dir, Port: ensured.Port()})
	if err != nil {
		return state.PluginConversationSession{}, err
	}
	linked, won, err := m.store.LinkPluginConversation(ctx, key,
		state.PluginConversationSession{PlatformID: platformID, SessionID: created.ID})
	if err != nil {
		return state.PluginConversationSession{}, err
	}
	if !won {
		log.WithFields(log.Fields{"plugin_id": key.PluginID, "session_id": created.ID, "mapped_session_id": linked.SessionID}).
			Warn("abandoning conversation session that lost the mapping claim")
	}
	return linked, nil
}

// ReplyToConversation records the session's completed assistant turn for
// delivery to the originating thread. Sessions with no linked thread are
// ignored. The mapping is read from the database, so a turn that completes
// after a restart still finds its thread.
//
// This function never talks to the provider. It appends the reply to the
// durable outbox and wakes the delivery pump: a disconnect, a plugin crash or a
// host restart between here and the post replays the delivery instead of losing
// a completed reply.
func (m *Module) ReplyToConversation(ctx context.Context, platformID, sessionID string) {
	if m.replyToConversation(ctx, platformID, sessionID) {
		m.retryCompletedTurn("conversation", platformID, sessionID, m.replyToConversation)
	}
}

// replyToConversation is one ReplyToConversation attempt. It reports whether
// stored history still trails a turn the live lifecycle reports finished.
func (m *Module) replyToConversation(ctx context.Context, platformID, sessionID string) bool {
	if m.store == nil {
		return false
	}
	b, err := m.binding(ctx, platformID, sessionID)
	if err != nil {
		return false
	}
	key, linked, err := m.store.GetPluginConversationThread(ctx,
		state.PluginConversationSession{PlatformID: b.PublicPlatform, SessionID: b.PublicSession})
	if err != nil || !linked {
		return false
	}
	platformID, sessionID = b.Platform, b.Session
	adapter, ok := m.deps.Adapter(ctx, platformID, sessionID)
	if !ok {
		return false
	}
	want, skip, err := m.conversationReplyAlreadyRecorded(ctx, adapter, key, sessionID)
	if err != nil {
		log.WithError(err).WithField("session_id", sessionID).Warn("checking conversation reply receipt")
		return false
	} else if skip {
		return false
	}
	detail, behind, err := readCompletedTurn(ctx, adapter, sessionID, want)
	if err != nil || detail == nil {
		log.WithError(err).WithField("session_id", sessionID).Warn("reading completed turn for conversation reply")
		return false
	}
	// A trailing transcript is still read: it may hold an unrecorded earlier
	// turn. Only the retry decision depends on behind.
	messageID, text := latestAssistantText(detail.Messages, detail.Parts)
	if behind && messageID == want {
		return true // the stored reply is still its streamed prefix
	}
	// A session.changed event can arrive before session.idle. It is a recovery
	// path for a missed idle edge, never permission to publish a partial turn.
	if detail.Session == nil || !conversationReplyReady(detail.Session.Status) {
		return behind
	}
	prefix, err := pluginSessionReference(ctx, adapter, sessionID)
	if err != nil {
		return behind
	}
	// A failed turn produces no answer, or a partial one, so the thread needs
	// telling that this is where it stopped. Keyed on the message the error is
	// recorded against — an error always lands on the last assistant message —
	// so a repeated idle edge for the same failed turn reports once, while the
	// next turn's failure is a new notice.
	if messageID != "" && detail.Session.Status == db.StatusError {
		m.appendConversationNotice(ctx, key, prefix+conversationNoticeOutcome+"error:"+messageID,
			m.conversationNoticeFor(ctx, "error", platformID, sessionID))
	}
	if text == "" {
		return behind
	}
	// The message ID keys the append, so a repeated idle edge for the same
	// completed turn adds no second delivery. The receipt outlives the
	// delivery, so this holds after the reply has been acknowledged.
	delivery, err := m.store.AppendPluginConversationReply(ctx, key, prefix+":"+messageID, text)
	if err != nil {
		log.WithError(err).WithFields(log.Fields{"plugin_id": key.PluginID, "session_id": sessionID}).
			Error("recording completed reply for delivery")
		return behind
	}
	if delivery != 0 {
		m.conversationOutbox.kick()
	}
	return behind
}

func conversationReplyReady(status db.SessionStatus) bool {
	return status == db.StatusWaiting || status == db.StatusDone || status == db.StatusError
}

// reconcileConversationReplies is the backstop for OpenCode instances that
// omit terminal idle/changed events. The outbox's session:message key makes
// recovery safe. Idle/changed events handle normal delivery; Run scans at
// startup and every five minutes to recover missed events.
func (m *Module) reconcileConversationReplies(ctx context.Context) {
	if m.store == nil {
		return
	}
	sessions, err := m.store.ListPluginConversationSessions(ctx)
	if err != nil {
		log.WithError(err).Warn("listing conversation sessions for reply reconciliation")
		return
	}
	// The sweep is itself the periodic retry, so it schedules no backoff.
	for _, session := range sessions {
		m.replyToConversation(ctx, session.PlatformID, session.SessionID)
	}
}

// latestAssistantText is the newest assistant answer, sanitized for
// conversation.v1: v1 replies are the plain assistant answer.
func latestAssistantText(messages []db.Message, parts []db.Part) (string, string) {
	if id, text := db.LatestAssistantText(messages, parts); id != "" {
		return id, conversationReplyText(text)
	}
	return "", ""
}

// conversationReplyText makes host-authored assistant output satisfy the
// capability's text rules. Assistant answers can contain terminal escapes and
// other control characters; dropping the whole reply over one would be worse.
func conversationReplyText(text string) string {
	text = strings.Map(func(r rune) rune {
		if r == '\n' || r == '\r' || r == '\t' || (r >= 0x20 && r != 0x7f) {
			return r
		}
		return -1
	}, strings.ToValidUTF8(text, ""))
	text = strings.TrimSpace(text)
	if len(text) > plugins.ConversationMaxTextBytes {
		text = strings.ToValidUTF8(text[:plugins.ConversationMaxTextBytes], "")
	}
	return text
}
