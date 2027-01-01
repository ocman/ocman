package server

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/ocman/ocman/internal/conversationread"
	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/httpx"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/platforms/identity"
	"github.com/ocman/ocman/internal/projectsmod"
	"github.com/ocman/ocman/internal/queuesvc"
	"github.com/ocman/ocman/internal/sessioncatalog"
	"github.com/ocman/ocman/internal/sessionhandoff"
	"github.com/ocman/ocman/internal/state"
	"github.com/ocman/ocman/internal/statev2"
	log "github.com/sirupsen/logrus"
)

// stateTarget resolves the state platform for a seen, pin, archive or snooze
// write. A switched conversation's flags live under its original platform and
// public ID, which survive every switch.
func (s *Server) stateTarget(w http.ResponseWriter, r *http.Request, id, hint string) (string, sessionhandoff.Segment, bool) {
	httpx.AddLogFields(w, log.Fields{"session_id": id, "platform": hint})
	a, err := s.handoffModule().Active(r.Context(), id)
	if err != nil {
		httpx.ServerError(w, "reading conversation binding", err)
		return "", a, false
	}
	if a.Root == "" {
		platform, ok := s.validateStateRequest(w, r, id, hint)
		return platform, a, ok
	}
	if err := s.checkConversationOwner(hint, a.Platform); err != nil {
		writeIdentityError(w, err)
		return "", a, false
	}
	original, err := s.handoffModule().Original(r.Context(), a.Root)
	if err != nil {
		httpx.ServerError(w, "reading conversation identity", err)
		return "", a, false
	}
	return s.sessionStatePlatform(original), a, true
}

// conversationStateKeys maps each switched conversation's public ID and active
// binding to the key its user state is stored under.
func (s *Server) conversationStateKeys(ctx context.Context) (map[string]state.Key, error) {
	bindings, err := s.handoffModule().Sidebar(ctx)
	if err != nil {
		return nil, err
	}
	return s.bindingStateKeys(bindings), nil
}

// committedStateKeys is conversationStateKeys for the given rows only. A page
// that shows a few sessions must not read every switched conversation.
func (s *Server) committedStateKeys(ctx context.Context, rows []db.Session) (map[string]state.Key, error) {
	ids := make([]string, len(rows))
	for i := range rows {
		ids[i] = rows[i].ID
	}
	bindings, err := s.handoffModule().BindingsCommitted(ctx, ids)
	if err != nil {
		return nil, err
	}
	return s.bindingStateKeys(bindings), nil
}

func (s *Server) bindingStateKeys(bindings []sessionhandoff.SidebarBinding) map[string]state.Key {
	keys := make(map[string]state.Key, 2*len(bindings))
	for _, b := range bindings {
		key := state.Key{Platform: s.sessionStatePlatform(b.Original), SessionID: b.Root}
		keys[b.Root], keys[b.Binding] = key, key
	}
	return keys
}

// stateKeyFor is the single-session form of conversationStateKeys.
func (s *Server) stateKeyFor(ctx context.Context, platform, id string) (state.Key, error) {
	key := state.Key{Platform: s.sessionStatePlatform(platform), SessionID: id}
	a, err := s.handoffModule().Active(ctx, id)
	if err != nil || a.Root == "" {
		return key, err
	}
	original, err := s.handoffModule().Original(ctx, a.Root)
	return state.Key{Platform: s.sessionStatePlatform(original), SessionID: a.Root}, err
}

// stateEventTarget names the execution that carries a switched conversation's
// state events. Events naming the public ID could come from its retired first
// execution and are not published.
func (s *Server) stateEventTarget(platform, id string) (string, string) {
	if a, err := s.handoffModule().Active(s.lifetime(), id); err == nil && a.Root == id {
		return a.Platform, a.Binding
	}
	return platform, id
}

// validateSnooze stores a switched conversation's snooze under its durable key.
func (s *Server) validateSnooze(w http.ResponseWriter, r *http.Request, id, hint string) (string, bool) {
	platform, a, ok := s.stateTarget(w, r, id, hint)
	if ok && a.Root != "" && a.Root != id {
		http.Error(w, "session not found", http.StatusNotFound)
		return "", false
	}
	return platform, ok
}

// broadcastSnooze sends a switched conversation's snooze events through its
// active execution, like the other state events.
func (s *Server) broadcastSnooze(event string, data []byte) {
	var fields map[string]any
	if json.Unmarshal(data, &fields) == nil {
		platform, _ := fields["platform"].(string)
		id, _ := fields["sessionID"].(string)
		fields["platform"], fields["sessionID"] = s.stateEventTarget(platform, id)
		data, _ = json.Marshal(fields)
	}
	s.broadcastGlobalEvent(event, data)
}

func (s *Server) checkConversationOwner(hint, active string) error {
	if hint == "" {
		return nil
	}
	owner, _ := platforms.SplitPlatformID(hint)
	target, _ := platforms.SplitPlatformID(active)
	if owner != "" {
		if _, ok := s.registry.Get(platforms.ID(hint)); !ok {
			return platforms.ErrPlatformUnreachable
		}
	}
	if owner != target {
		return platforms.ErrNotFound
	}
	return nil
}

func (s sessionMCPService) readBinding(ctx context.Context, platform, id string) (sessionhandoff.Segment, string, string, error) {
	a, err := s.server.handoffModule().Active(ctx, id)
	if err != nil || a.Root == "" {
		return a, platform, id, err
	}
	return a, a.Platform, a.Binding, s.server.checkConversationOwner(platform, a.Platform)
}

// retainedSegment reads an earlier local segment from state_conv.db after its
// platform was disabled or removed; history import already copied it there.
func (s *Server) retainedSegment(ctx context.Context, platform, id string, limit, offset int) (*platforms.SessionDetail, error) {
	key, err := s.retainedSegmentKey(ctx, id)
	if err != nil {
		return nil, err
	}
	page, err := s.historyAnalytics.Store.ReadConversation(ctx, key, limit, offset)
	if err != nil {
		return nil, err
	}
	if !statev2.ReadableConversationFormat(page.Session.ReadFormat) {
		return nil, platforms.ErrHistoryUnavailable
	}
	return conversationread.Convert(page, &platforms.ConversationHead{Pricing: s.historyPricing}, platform)
}

func (s *Server) retainedSegmentSummary(ctx context.Context, platform, id string) (*db.Session, error) {
	key, err := s.retainedSegmentKey(ctx, id)
	if err != nil {
		return nil, err
	}
	return conversationread.StoredSummary(ctx, s.historyAnalytics.Store, key, platform, &platforms.ConversationHead{Pricing: s.historyPricing})
}

func (s *Server) retainedSegmentKey(ctx context.Context, id string) (statev2.Key, error) {
	if s.historyAnalytics == nil || s.historyAnalytics.Store == nil {
		return statev2.Key{}, platforms.ErrHistoryUnavailable
	}
	catalogue, err := sessioncatalog.New(s.stateDB)
	if err != nil {
		return statev2.Key{}, err
	}
	row, err := catalogue.Get(ctx, id)
	if err != nil {
		return statev2.Key{}, err
	}
	if row.OwnerID != s.historyOwner || row.Purged {
		return statev2.Key{}, platforms.ErrNotFound
	}
	instance, err := s.historyAnalytics.Store.FindInstance(ctx, s.historyOwner, row.Platform, row.SourceKey)
	if errors.Is(err, statev2.ErrNotFound) {
		err = platforms.ErrHistoryUnavailable
	}
	return statev2.Key{InstanceID: instance.ID, SessionID: id}, err
}

func (s *Server) sessionPermissionDefaults(ctx context.Context, dir, owner string) ([]platforms.PermissionRule, error) {
	defaults, err := projectsmod.LoadDefaults(ctx, s.stateDB, dir, owner)
	if err != nil || defaults == nil {
		return nil, err
	}
	return defaults.PermissionRules()
}

func (s *Server) handoffModule() *sessionhandoff.Module {
	return s.sessionHandoff.get(func() *sessionhandoff.Module {
		return &sessionhandoff.Module{Deps: sessionhandoff.Deps{
			Store: s.stateDB, Lookup: func(id platforms.ID) (platforms.Platform, bool) { return s.registry.Get(id) },
			Retained:        s.retainedSegment,
			RetainedSummary: s.retainedSegmentSummary,
			LocalNotices:    s.EnrichRemoteSessionDetail,
			Switched:        s.prWorkflowModule().Switched,
			Queued:          s.queueModule().Held,
			Sessions:        s.sessions,
			AutoApprove: func(ctx context.Context, platform, id string, enabled *bool) (bool, bool, error) {
				adapter, ok := s.registry.Get(platforms.ID(platform))
				if !ok {
					return false, false, platforms.ErrPlatformUnreachable
				}
				state, err := s.SessionAutoApprove(ctx, adapter, id, enabled)
				return state.Enabled, state.Overridden, err
			},
			QueueChanged: s.broadcastQueueUpdated,
			Create: func(w http.ResponseWriter, r *http.Request, p string, req platforms.CreateSessionRequest) (*platforms.CreateSessionResponse, error) {
				_, port, ok := s.ensureProjectForCreate(w, r, p, req.Directory)
				if !ok {
					return nil, nil
				}
				req.Port = port
				rules, err := s.sessionPermissionDefaults(r.Context(), req.Directory, remoteIDForPlatform(p))
				if err != nil {
					return nil, err
				}
				return s.sessions.CreateConfigured(r.Context(), p, req, rules)
			}}}
	})
}

// enqueueConversation queues hub-originated work, such as PR watch notices, for
// a conversation's active execution. Callers may name any of its executions; a
// retired one would run the work where the conversation no longer shows it.
// Requests already routed by withOwnedSessionPath carry their segment.
func (s *Server) enqueueConversation(ctx context.Context, platform string, force bool, req platforms.SendMessageRequest) error {
	_, err := s.enqueueConversationFrom(ctx, "", platform, force, req)
	return err
}

// enqueueConversationFrom is enqueueConversation with recorded provenance.
func (s *Server) enqueueConversationFrom(ctx context.Context, queuedBy, platform string, force bool, req platforms.SendMessageRequest) (queuesvc.Receipt, error) {
	if s.stateDB != nil && identity.IsSessionID(req.SessionID) && sessionhandoff.Current(ctx).Root == "" {
		m := s.handoffModule()
		a, err := m.Active(ctx, req.SessionID)
		if err != nil {
			return queuesvc.Receipt{}, err
		}
		if a.Root != "" {
			// Hold the switch lock so the conversation cannot move between
			// resolution and admission; a held message then blocks switching.
			unlock, ok := m.Lock(a.Root)
			if !ok {
				return queuesvc.Receipt{}, errSessionMutationInProgress
			}
			defer unlock()
		}
		// Before the first switch there is no segment and no lock above. The
		// admission fence covers that case too, so the row is written before
		// the switch moves the queue or after it, on the new binding.
		a, release, err := s.admitConversation(ctx, req.SessionID)
		if errors.Is(err, sessionhandoff.ErrSwitching) {
			return queuesvc.Receipt{}, errSessionMutationInProgress
		}
		if err != nil {
			return queuesvc.Receipt{}, err
		}
		defer release()
		if a.Root != "" {
			owner, _ := platforms.SplitPlatformID(platform)
			activeOwner, _ := platforms.SplitPlatformID(a.Platform)
			if owner != activeOwner {
				return queuesvc.Receipt{}, platforms.ErrNotFound
			}
			platform, req.SessionID = a.Platform, a.Binding
		}
	}
	afterEnqueueResolved()
	return s.queueSvc().EnqueueFrom(ctx, queuedBy, platform, force, req)
}

// afterEnqueueResolved lets tests pause between resolving the binding and
// writing the queued row.
var afterEnqueueResolved = func() {}

// admitConversation enters the conversation's queue admission fence, keyed by
// its root or, before a first switch, by id, which becomes that root. It
// returns the binding read under the fence, valid until release.
func (s *Server) admitConversation(ctx context.Context, id string) (sessionhandoff.Segment, func(), error) {
	m := s.handoffModule()
	a, err := m.Active(ctx, id)
	if err != nil {
		return a, nil, err
	}
	key := cmp.Or(a.Root, id)
	release, err := m.Admit(key)
	if err != nil {
		return a, nil, err
	}
	if a, err = m.Active(ctx, id); err != nil || cmp.Or(a.Root, id) != key {
		// Only a destination committed in between changes the key.
		release()
		return a, nil, cmp.Or(err, sessionhandoff.ErrSwitching)
	}
	return a, release, nil
}

// fenceQueueDelivery admits one queue drain for a conversation. It defers,
// without counting a failure, while a switch runs or while the active
// execution still owes its transfer brief: the next direct send carries it,
// and a drained follow-up would reach the destination without it.
func (s *Server) fenceQueueDelivery(ctx context.Context, _ string, id string) (func(), error) {
	if s.stateDB == nil || !identity.IsSessionID(id) {
		return func() {}, nil
	}
	a, release, err := s.admitConversation(ctx, id)
	if errors.Is(err, sessionhandoff.ErrSwitching) {
		return nil, queuesvc.ErrDeferred
	}
	if err != nil {
		return nil, err
	}
	if a.AwaitingDelivery() && a.Binding == id {
		release()
		return nil, queuesvc.ErrDeferred
	}
	return release, nil
}
