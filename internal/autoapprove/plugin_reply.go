package autoapprove

import (
	"context"
	"errors"
	"time"

	log "github.com/sirupsen/logrus"

	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/state"
)

// BeginPluginReply marks a plugin's reply as being sent, so that the agent's
// reply event is credited to the plugin whether it arrives before or after the
// adapter returns. The caller passes the adapter's result to the returned
// function.
func (s *Service) BeginPluginReply(sessionID, permissionID, reply string) func(context.Context, error) {
	if s == nil {
		return func(context.Context, error) {}
	}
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
	// An automatic reply already on its way owns the event.
	held := !status.aiResponseInFlight && !status.aiResponseSucceeded
	if held {
		status.aiResponseInFlight, status.expectedAIReply = true, reply
	}
	s.autoApproveMu.Unlock()
	return func(ctx context.Context, err error) {
		s.finishPluginReply(ctx, sessionID, permissionID, reply, held, err)
	}
}

func (s *Service) finishPluginReply(ctx context.Context, sessionID, permissionID, reply string, held bool, err error) {
	delivered := err == nil || errors.Is(err, platforms.ErrReplyUnrecorded)
	var observed string
	var observedAt int64
	if held {
		s.autoApproveMu.Lock()
		if status := s.autoApprove[autoApproveKey(sessionID, permissionID)]; status != nil {
			observed, observedAt = status.pendingObservedReply, status.pendingObservedAt
			status.pendingObservedReply, status.pendingObservedAt = "", 0
			status.aiResponseInFlight = false
			status.aiResponseSucceeded = delivered && (observed == "" || observed == reply)
		}
		s.autoApproveMu.Unlock()
	}
	switch {
	case delivered && (observed == "" || observed == reply):
		s.recordReplyLifecycle(sessionID, permissionID, reply, time.Now().UnixMilli(), state.ApprovalActorPlugin)
		s.captureReply(ctx, sessionID, permissionID, reply, state.ApprovalActorPlugin)
	case observed == "":
	case delivered || platforms.IsMissing(err):
		// Someone else's answer was first.
		s.recordUserLifecycle(sessionID, permissionID, observed, observedAt)
		s.scheduleUserReplyCapture(ctx, sessionID, permissionID, observed)
	default:
		// The request could have succeeded before its transport failed.
		log.WithFields(log.Fields{"sessionID": sessionID, "permissionID": permissionID}).
			Warn("autoapprove: reply source ambiguous after a failed plugin reply; skipping approval audit")
	}
}
