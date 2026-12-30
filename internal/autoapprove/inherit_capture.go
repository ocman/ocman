package autoapprove

import (
	"context"
	"encoding/json"
	"time"

	log "github.com/sirupsen/logrus"

	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/state"
)

// askedPermission is the slice of a permission.asked event retained
// until the matching permission.replied arrives, so a user approval
// can be persisted with the original asked snapshot. See issue #101.
type askedPermission struct {
	platformID        string
	permission        string
	patterns          []string
	metadata          map[string]any
	askedAt           int64
	lifecycleEnabled  bool
	lifecycleObserved bool
	directory         string
	directoryErr      error
	contextBound      bool
}

// askedCacheMax bounds the in-memory asked cache. A permission that is
// never replied to leaks one entry; the cap keeps a runaway session
// from growing the map without bound. When full, the oldest-inserted
// key wins eviction is not tracked (Go map order is undefined), so we
// simply drop a single arbitrary entry — good enough for a soft cache
// whose only job is to bridge asked -> replied within one session.
//
// ponytail: arbitrary-drop eviction, not true LRU; switch to a ring
// buffer of keys if a pathological session ever fills this.
const askedCacheMax = 2048

const approvalPersistenceTimeout = 5 * time.Second

// rememberAsked stores the asked-side data for (sessionID, permissionID)
// so a later approval can be recorded with the first observed snapshot.
// No-op on nil receiver. Bounded by askedCacheMax.
func (s *Service) rememberAsked(platformID, sessionID, permissionID, permission string, patterns []string, metadata map[string]any) askedPermission {
	return s.rememberAskedWithLifecycle(platformID, sessionID, permissionID, permission, patterns, metadata, false, "", nil)
}

func (s *Service) rememberAskedForEnsure(platformID, sessionID, permissionID, permission string, patterns []string, metadata map[string]any) askedPermission {
	ap := s.rememberAsked(platformID, sessionID, permissionID, permission, patterns, metadata)
	ap.lifecycleObserved = false
	return ap
}

func (s *Service) observeAskedLifecycle(sessionID, permissionID string, ap askedPermission, enabled bool, directory string, directoryErr error) askedPermission {
	ap.lifecycleEnabled = enabled
	ap.lifecycleObserved = true
	ap.directory = directory
	ap.directoryErr = directoryErr
	key := autoApproveKey(sessionID, permissionID)
	s.askedCacheMu.Lock()
	if _, ok := s.askedCache[key]; ok {
		s.askedCache[key] = ap
	}
	s.askedCacheMu.Unlock()
	return ap
}

func (s *Service) rememberAskedWithLifecycle(platformID, sessionID, permissionID, permission string, patterns []string, metadata map[string]any, lifecycleEnabled bool, directory string, directoryErr error) askedPermission {
	if s == nil || permissionID == "" {
		return askedPermission{}
	}
	key := autoApproveKey(sessionID, permissionID)
	s.askedCacheMu.Lock()
	defer s.askedCacheMu.Unlock()
	if s.askedCache == nil {
		s.askedCache = make(map[string]askedPermission)
	}
	if existing, exists := s.askedCache[key]; exists {
		return existing
	}
	if len(s.askedCache) >= askedCacheMax {
		for k := range s.askedCache {
			delete(s.askedCache, k)
			break
		}
	}
	ap := askedPermission{
		platformID:        platformID,
		permission:        permission,
		patterns:          append([]string(nil), patterns...),
		metadata:          cloneMetadata(metadata),
		askedAt:           time.Now().UnixMilli(),
		lifecycleEnabled:  lifecycleEnabled,
		lifecycleObserved: true,
		directory:         directory,
		directoryErr:      directoryErr,
	}
	s.askedCache[key] = ap
	return ap
}

// getAsked returns the asked-side data without removing it. The snapshot is
// retained until persistence succeeds so a transient store failure can retry.
func (s *Service) getAsked(sessionID, permissionID string) (askedPermission, bool) {
	if s == nil {
		return askedPermission{}, false
	}
	key := autoApproveKey(sessionID, permissionID)
	s.askedCacheMu.Lock()
	defer s.askedCacheMu.Unlock()
	ap, ok := s.askedCache[key]
	return ap, ok
}

func (s *Service) forgetAsked(sessionID, permissionID string) {
	key := autoApproveKey(sessionID, permissionID)
	s.askedCacheMu.Lock()
	delete(s.askedCache, key)
	s.askedCacheMu.Unlock()
}

// HandlePermissionReplied is the single handler for a permission.replied
// event. It always cancels any in-flight judge for the permission. User
// approvals are persisted for command footnotes; only "always" is later
// inherited by worktree children.
//
// platformID scopes the persisted row; it is taken from the asked-side
// cache entry (the platform that saw the original permission.asked) so
// the record lands under the right platform even when the caller only
// knows the connection's platform.
func (s *Service) HandlePermissionReplied(ctx context.Context, sessionID, permissionID, reply string) {
	if s == nil {
		return
	}
	repliedAt := time.Now().UnixMilli()
	s.Cancel(sessionID, permissionID)

	s.autoApproveMu.Lock()
	status := s.autoApprove[autoApproveKey(sessionID, permissionID)]
	if status != nil && status.aiResponseInFlight {
		status.pendingObservedReply = reply
		status.pendingObservedAt = repliedAt
		s.autoApproveMu.Unlock()
		return
	}
	if status != nil && status.aiResponseSucceeded {
		s.autoApproveMu.Unlock()
		return
	}
	s.autoApproveMu.Unlock()
	if s.replayRecordedApproval(ctx, sessionID, permissionID) {
		return
	}
	s.recordUserLifecycle(sessionID, permissionID, reply, repliedAt)
	s.scheduleUserReplyCapture(ctx, sessionID, permissionID, reply)
}

// HandleDirectPermissionReply records a reply that an ocman request already
// delivered successfully. Unlike an observed event, it cannot be the AI
// response and is always eligible for user attribution.
func (s *Service) HandleDirectPermissionReply(ctx context.Context, sessionID, permissionID, reply string) {
	if s == nil {
		return
	}
	s.recordUserLifecycle(sessionID, permissionID, reply, time.Now().UnixMilli())
	s.Cancel(sessionID, permissionID)
	if !s.claimUserReplyCapture(sessionID, permissionID) {
		return
	}
	persistCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), approvalPersistenceTimeout)
	defer cancel()
	s.captureReply(persistCtx, sessionID, permissionID, reply, state.ApprovalActorUser)
}

func (s *Service) scheduleUserReplyCapture(ctx context.Context, sessionID, permissionID, reply string) {
	if !s.claimUserReplyCapture(sessionID, permissionID) {
		return
	}
	s.audit(func() {
		persistCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), approvalPersistenceTimeout)
		defer cancel()
		s.captureReply(persistCtx, sessionID, permissionID, reply, state.ApprovalActorUser)
	})
}

func (s *Service) claimUserReplyCapture(sessionID, permissionID string) bool {
	key := autoApproveKey(sessionID, permissionID)
	s.autoApproveMu.Lock()
	defer s.autoApproveMu.Unlock()
	if s.autoApprove == nil {
		s.autoApprove = make(map[string]*autoApproveStatus)
	}
	status := s.autoApprove[key]
	if status == nil {
		status = &autoApproveStatus{}
		s.autoApprove[key] = status
	}
	if status.userCaptureStarted {
		return false
	}
	status.userCaptureStarted = true
	return true
}

// captureReply persists and announces an approval by the user or a plugin.
func (s *Service) captureReply(ctx context.Context, sessionID, permissionID, reply string, actor state.ApprovalActor) {
	defer s.finishUserReplyCapture(sessionID, permissionID)
	if reply != "once" && reply != "always" {
		s.forgetAsked(sessionID, permissionID)
		return
	}
	ap, ok := s.getAsked(sessionID, permissionID)
	if !ok {
		// No asked-side data (e.g. ocman started after the prompt, or
		// the asked event was never observed). Nothing to persist.
		log.WithFields(log.Fields{
			"session_id":    sessionID,
			"permission_id": permissionID,
		}).Debug("autoapprove: approval with no cached asked data; skipping capture")
		return
	}
	approvedAt := time.Now().UnixMilli()
	persisted := s.deps.Store == nil
	if s.deps.Store != nil {
		var persistErr error
		for range 2 {
			persistErr = s.deps.Store.RecordApprovedPermission(
				ctx,
				ap.platformID,
				sessionID,
				state.ApprovedPermission{
					PermissionID:   permissionID,
					PermissionText: ap.permission,
					Patterns:       ap.patterns,
					JudgeSessionID: "",
					Reasoning:      "",
					ApprovedBy:     actor,
					Reply:          state.ApprovalReply(reply),
					Metadata:       ap.metadata,
					AskedAt:        ap.askedAt,
					ApprovedAt:     approvedAt,
				},
			)
			if persistErr == nil {
				persisted = true
				break
			}
		}
		if persistErr != nil {
			log.WithError(persistErr).WithFields(log.Fields{
				"session_id":    sessionID,
				"permission_id": permissionID,
			}).Warn("autoapprove: failed to persist approval")
		}
	}
	if persisted {
		s.forgetAsked(sessionID, permissionID)
	}

	patterns := ap.patterns
	if patterns == nil {
		patterns = []string{}
	}
	payload, err := json.Marshal(map[string]interface{}{
		"permissionId": permissionID,
		"sessionID":    sessionID,
		"permission":   ap.permission,
		"patterns":     patterns,
		"approvedBy":   string(actor),
		"reply":        reply,
		"metadata":     ap.metadata,
		"askedAt":      ap.askedAt,
		"approvedAt":   approvedAt,
	})
	if err != nil {
		return
	}
	if actor == state.ApprovalActorPlugin {
		// The plugin is waiting for its call, which no viewer may hold up.
		for _, sink := range s.lookupSinks(sessionID) {
			if !sink.enqueue("ocman.permission.approved", payload, nil) {
				log.WithField("session_id", sessionID).Debug("autoapprove: viewer too far behind; it reads the approval from history")
			}
		}
		return
	}
	s.emitSessionSseEvent(sessionID, "ocman.permission.approved", payload)
}

func (s *Service) beginAIResponse(sessionID, permissionID string, expectedReply ...string) {
	key := autoApproveKey(sessionID, permissionID)
	s.autoApproveMu.Lock()
	if s.autoApprove == nil {
		s.autoApprove = make(map[string]*autoApproveStatus)
	}
	status := s.autoApprove[key]
	if status == nil {
		status = &autoApproveStatus{}
		s.autoApprove[key] = status
	}
	status.aiResponseInFlight = true
	status.aiResponseSucceeded = false
	status.pluginReply = false
	status.expectedAIReply = "once"
	if len(expectedReply) > 0 {
		status.expectedAIReply = expectedReply[0]
	}
	s.autoApproveMu.Unlock()
}

func (s *Service) finishAIResponse(sessionID, permissionID string, succeeded bool) bool {
	key := autoApproveKey(sessionID, permissionID)
	s.autoApproveMu.Lock()
	status := s.autoApprove[key]
	if status == nil {
		s.autoApproveMu.Unlock()
		return false
	}
	status.aiResponseInFlight = false
	reply := status.pendingObservedReply
	repliedAt := status.pendingObservedAt
	userWon := reply != "" && reply != status.expectedAIReply
	status.aiResponseSucceeded = succeeded && !userWon
	status.pendingObservedReply = ""
	status.pendingObservedAt = 0
	s.autoApproveMu.Unlock()
	if userWon {
		s.recordUserLifecycle(sessionID, permissionID, reply, repliedAt)
		s.scheduleUserReplyCapture(context.Background(), sessionID, permissionID, reply)
		return false
	}
	if !succeeded && reply != "" {
		// The reply could be from another client, or our request could have
		// succeeded before its transport failed. Do not guess its provenance.
		log.WithFields(log.Fields{
			"session_id":    sessionID,
			"permission_id": permissionID,
		}).Warn("autoapprove: reply source ambiguous after AI response failure; skipping approval audit")
	}
	return succeeded
}

func (s *Service) finishUserReplyCapture(sessionID, permissionID string) {
	key := autoApproveKey(sessionID, permissionID)
	s.autoApproveMu.Lock()
	defer s.autoApproveMu.Unlock()
	status := s.autoApprove[key]
	if status == nil {
		return
	}
	status.userCaptureStarted = false
	if status.cancel == nil && status.judgeStartsAt == 0 && !status.checking && status.verdict == "" &&
		status.reasoning == "" && !status.aiResponseInFlight && !status.aiResponseSucceeded && status.pendingObservedReply == "" {
		delete(s.autoApprove, key)
	}
}

func cloneMetadata(metadata map[string]any) map[string]any {
	if metadata == nil {
		return map[string]any{}
	}
	b, err := json.Marshal(metadata)
	if err != nil {
		return map[string]any{}
	}
	var cloned map[string]any
	if json.Unmarshal(b, &cloned) != nil {
		return map[string]any{}
	}
	return cloned
}

// approvalReader is the optional store read that resolves who answered a
// permission (*state.DB).
type approvalReader interface {
	ApprovedPermission(ctx context.Context, platform, sessionID, permissionID string) (state.ApprovedPermission, bool, error)
}

// replayRecordedApproval handles the reply to a permission the AI or a plugin
// already approved and recorded, observed again by a pipeline that has no
// memory of it (a restart replays the agent's events): lifecycle, notice and
// resolution report the recorded approval, never a user reply.
func (s *Service) replayRecordedApproval(ctx context.Context, sessionID, permissionID string) bool {
	reader, ok := s.deps.Store.(approvalReader)
	asked, cached := s.getAsked(sessionID, permissionID)
	if !ok || !cached {
		return false
	}
	row, found, err := reader.ApprovedPermission(ctx, asked.platformID, sessionID, permissionID)
	if err != nil {
		log.WithError(err).WithFields(log.Fields{"session_id": sessionID, "permission_id": permissionID}).
			Warn("autoapprove: reading the recorded approval; attributing the reply to the user")
	}
	if !found || row.UserApproved() {
		return false
	}
	s.forgetAsked(sessionID, permissionID)
	resolution, event := state.PermissionResolutionAutoApproved, "ocman.permission.auto-approved"
	if row.ApprovedBy == state.ApprovalActorPlugin {
		resolution, event = state.PermissionResolutionPluginOnce, "ocman.permission.approved"
	}
	s.persistLifecycle(asked, sessionID, permissionID, state.PermissionLifecycle{
		ResolvedAt: row.ApprovedAt,
		Resolution: resolution,
	})
	patterns := row.Patterns
	if patterns == nil {
		patterns = []string{}
	}
	payload, err := json.Marshal(map[string]interface{}{
		"permissionId": permissionID,
		"sessionID":    sessionID,
		"permission":   row.PermissionText,
		"patterns":     patterns,
		"reasoning":    row.Reasoning,
		"approvedBy":   string(row.ApprovedBy),
		"reply":        string(row.Reply),
		"metadata":     row.Metadata,
		"askedAt":      row.AskedAt,
		"approvedAt":   row.ApprovedAt,
	})
	if err == nil {
		s.emitSessionSseEvent(sessionID, event, payload)
	}
	if row.ApprovedBy == state.ApprovalActorAI {
		s.broadcastPermissionResolved(platforms.ID(asked.platformID), sessionID, permissionID, "auto-approved")
	}
	return true
}
