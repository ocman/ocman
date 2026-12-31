package server

import (
	"cmp"
	"context"
	"errors"
	"strings"

	internalmcp "github.com/ocman/ocman/internal/mcp"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/queuesvc"
	"github.com/ocman/ocman/internal/sessionhandoff"
	"github.com/ocman/ocman/internal/state"
)

// queuedPreviewRunes bounds each held message in a listing.
const queuedPreviewRunes = 200

// QueueSessionMessage holds a prompt until the recipient's current turn ends.
// It is held in ocman's queue, not the platform's own: only ocman's records who
// queued a message, which cancelling depends on. At delivery it still joins
// messages the platform holds, and can then no longer be cancelled. An idle recipient gets the
// prompt at once through the same delivery path.
func (s sessionMCPService) QueueSessionMessage(ctx context.Context, caller *internalmcp.SessionCaller, platform, id, prompt string) (internalmcp.QueuedSession, error) {
	queuedBy, err := s.queueProvenance(ctx, caller)
	if err != nil {
		return internalmcp.QueuedSession{}, err
	}
	ctx, platform, id, public, release, err := s.mutableTarget(ctx, platform, id)
	if err != nil {
		return internalmcp.QueuedSession{}, err
	}
	defer release()
	// Only a direct send carries the switch brief; a held one would wait for it.
	if sessionhandoff.Current(ctx).AwaitingDelivery() {
		return internalmcp.QueuedSession{}, internalmcp.ErrQueueAfterSwitch
	}
	if err := s.server.queueModule().RefuseReadOnly(ctx, platform, id); err != nil {
		return internalmcp.QueuedSession{}, internalmcp.ErrSessionReadOnly
	}
	if s.server.queueModule().External(ctx, platform, id) {
		return internalmcp.QueuedSession{}, platforms.ErrUserMustContinue
	}
	// Status can still read idle just after a direct send. Until that message
	// is answered, hold this one for the idle edge or the recovery sweep.
	_, _, _, settled, known := s.server.queueModule().LatestMessageState(ctx, platform, id)
	receipt, err := s.server.enqueueConversationFrom(ctx, queuedBy, platform, !known || !settled, platforms.SendMessageRequest{SessionID: id, Message: agentMessage(prompt)})
	if errors.Is(err, errSessionMutationInProgress) {
		return internalmcp.QueuedSession{}, internalmcp.ErrSessionChanging
	}
	if err != nil {
		return internalmcp.QueuedSession{}, err
	}
	// As for the dashboard: the recovery sweep never delivers to an archived
	// session, so a held prompt would otherwise be stranded.
	s.server.resurfaceAfterUserMessage(platform, id)
	out := internalmcp.QueuedSession{Platform: platform, SessionID: public, Sent: receipt.Sent, Queued: !receipt.Sent}
	if out.Queued {
		out.MessageID = receipt.ID
	}
	return out, nil
}

// HeldSessionMessages lists what waits for the session's current turn to end.
func (s sessionMCPService) HeldSessionMessages(ctx context.Context, caller *internalmcp.SessionCaller, platform, id string) (internalmcp.HeldMessages, error) {
	var out internalmcp.HeldMessages
	queuedBy, err := s.queueProvenance(ctx, caller)
	if err != nil {
		return out, err
	}
	a, platform, target, err := s.readBinding(ctx, platform, id)
	if err != nil {
		return out, err
	}
	if a.Root != "" && a.Root != id {
		return out, platforms.ErrNotFound
	}
	platform, target, _, err = s.resolveTarget(ctx, platform, target)
	if err != nil {
		return out, err
	}
	held, complete, err := s.server.queueModule().QueuedWithProvenance(ctx, platform, target)
	if err != nil {
		return out, err
	}
	out = internalmcp.HeldMessages{Platform: platform, SessionID: cmp.Or(a.Root, target), Messages: make([]internalmcp.HeldMessage, 0, len(held)), Incomplete: !complete}
	for _, m := range held {
		item := internalmcp.HeldMessage{ID: m.ID, Source: "other", Cancellable: mayCancel(queuedBy, m.QueuedBy), HasImages: m.HasImages, SwitchTo: m.SwitchTo, Blocked: m.Blocked, Error: m.Error, TimeCreated: m.CreatedAt}
		text := m.Text
		if state.IsAgentQueued(m.QueuedBy) {
			item.Source = "agent"
			text = strings.TrimSuffix(strings.TrimPrefix(text, agentMessageHead), agentMessageTail)
		}
		item.Text = queuedPreview(text)
		out.Messages = append(out.Messages, item)
	}
	return out, nil
}

// CancelHeldMessage drops a message an agent queued, never one of the user's.
func (s sessionMCPService) CancelHeldMessage(ctx context.Context, caller *internalmcp.SessionCaller, platform, id, messageID string) (internalmcp.CancelledMessage, error) {
	var out internalmcp.CancelledMessage
	queuedBy, err := s.queueProvenance(ctx, caller)
	if err != nil {
		return out, err
	}
	ctx, platform, id, public, release, err := s.mutableTarget(ctx, platform, id)
	if err != nil {
		return out, err
	}
	defer release()
	queue := s.server.queueModule()
	err = queue.Service().RemoveIf(ctx, platform, id, messageID, func(owner string) bool { return mayCancel(queuedBy, owner) })
	switch {
	case errors.Is(err, queuesvc.ErrNotRemovable):
		return out, internalmcp.ErrHeldByOther
	case errors.Is(err, queuesvc.ErrNotHeld):
		// The platform's own queue holds only messages without provenance.
		held, complete, listErr := queue.QueuedWithProvenance(ctx, platform, id)
		if listErr != nil {
			return out, listErr
		}
		for _, m := range held {
			if m.ID == messageID && m.QueuedBy == "" {
				return out, internalmcp.ErrHeldByOther
			}
		}
		if !complete {
			return out, internalmcp.ErrHeldUnknown
		}
		return out, internalmcp.ErrNotHeld
	case err != nil:
		return out, err
	}
	return internalmcp.CancelledMessage{Platform: platform, SessionID: public, MessageID: messageID, Cancelled: true}, nil
}

// mutableTarget resolves the execution an action changes and holds its
// conversation lock until release.
func (s sessionMCPService) mutableTarget(ctx context.Context, platform, id string) (context.Context, string, string, string, func(), error) {
	ctx, platform, id, public, release, err := s.activeBinding(ctx, platform, id)
	if errors.Is(err, errSessionMutationInProgress) {
		err = internalmcp.ErrSessionChanging
	}
	if err != nil {
		return ctx, "", "", "", release, err
	}
	platform, id, _, err = s.resolveTarget(ctx, platform, id)
	if err != nil {
		release()
		return ctx, "", "", "", func() {}, err
	}
	return ctx, platform, id, cmp.Or(public, id), release, nil
}

// queueProvenance names the caller in the queue. It is correlation, like all MCP
// caller context, not authentication; the user's messages stay safe because they
// carry no provenance at all. A caller that identifies
// itself must resolve: recording it as anonymous would let any agent cancel
// its messages.
func (s sessionMCPService) queueProvenance(ctx context.Context, caller *internalmcp.SessionCaller) (string, error) {
	if caller == nil {
		return state.QueuedByAgent, nil
	}
	row, err := s.server.sessions.LookupLocalCaller(ctx, caller.Kind, caller.SessionID)
	if internalmcp.CallerPending(err) {
		return "", internalmcp.ErrCallerPending
	}
	if err != nil {
		return "", internalmcp.ErrCallerUnverified
	}
	// A conversation keeps its public ID across platform switches.
	a, err := s.server.handoffModule().Active(ctx, row.ID)
	if err != nil {
		return "", err
	}
	return state.QueuedByAgentSession(cmp.Or(a.Root, row.ID)), nil
}

// mayCancel lets a caller drop its own messages, and those of agents that
// could not be told apart. Everything else belongs to someone else.
func mayCancel(caller, queuedBy string) bool {
	return queuedBy == state.QueuedByAgent || state.IsAgentQueued(queuedBy) && queuedBy == caller
}

func queuedPreview(text string) string {
	if runes := []rune(text); len(runes) > queuedPreviewRunes {
		return string(runes[:queuedPreviewRunes]) + "…"
	}
	return text
}
