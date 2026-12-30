package autoapprove

import (
	"context"
	"errors"
	"time"

	log "github.com/sirupsen/logrus"

	"github.com/ocman/ocman/internal/convevents"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/state"
)

// heldReply is a reply event waiting for the outcome of the plugin's own reply.
type heldReply struct {
	reply   string
	deliver func(by string) // must not block
}

// BeginPluginReply marks a plugin's reply as being sent, so that the agent's
// reply event is credited to the plugin whether it arrives before or after the
// adapter returns. The caller passes the adapter's result to the returned
// function.
func (s *Service) BeginPluginReply(ctx context.Context, platformID platforms.ID, req platforms.RespondPermissionRequest) func(context.Context, error) {
	if s == nil {
		return func(context.Context, error) {}
	}
	s.rememberPluginAsk(ctx, platformID, req)
	key := autoApproveKey(req.SessionID, req.PermissionID)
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
		status.aiResponseInFlight, status.expectedAIReply, status.pluginReply = true, req.Reply, true
	}
	s.autoApproveMu.Unlock()
	return func(ctx context.Context, err error) {
		s.finishPluginReply(ctx, req.SessionID, req.PermissionID, req.Reply, held, err)
	}
}

// rememberPluginAsk keeps the prompt the plugin answers. The watcher may not
// have seen it yet, and the audit needs what was asked.
func (s *Service) rememberPluginAsk(ctx context.Context, platformID platforms.ID, req platforms.RespondPermissionRequest) {
	if req.Prompt == nil {
		return
	}
	if _, seen := s.getAsked(req.SessionID, req.PermissionID); seen {
		return
	}
	enabled := s.effectiveOptIn(ctx, platformID, req.SessionID)
	var directory string
	var directoryErr error
	if enabled {
		directory, directoryErr = s.ResolveSessionDir(req.SessionID)
	}
	metadata, _ := req.Prompt["metadata"].(map[string]any)
	s.rememberAskedWithLifecycle(string(platformID), req.SessionID, req.PermissionID, req.Prompt.StringField("permission"),
		req.Prompt.StringsField("patterns"), metadata, enabled, directory, directoryErr)
}

func (s *Service) finishPluginReply(ctx context.Context, sessionID, permissionID, reply string, held bool, err error) {
	delivered := err == nil || errors.Is(err, platforms.ErrReplyUnrecorded)
	var observed string
	var observedAt int64
	var waiting []heldReply
	if held {
		key := autoApproveKey(sessionID, permissionID)
		s.autoApproveMu.Lock()
		if status := s.autoApprove[key]; status != nil {
			observed, observedAt = status.pendingObservedReply, status.pendingObservedAt
			status.pendingObservedReply, status.pendingObservedAt = "", 0
			waiting, status.heldReplies = status.heldReplies, nil
			status.aiResponseInFlight = false
			status.aiResponseSucceeded = delivered && (observed == "" || observed == reply)
			status.pluginReply = status.aiResponseSucceeded
			// Nobody answered. Without a judge or its verdict the entry would only
			// keep the pending prompt from being evaluated again.
			if !delivered && observed == "" && status.cancel == nil && status.verdict == "" &&
				!status.userCaptureStarted && status.manualResolvedAt == 0 {
				delete(s.autoApprove, key)
			}
		}
		s.autoApproveMu.Unlock()
	}
	for _, w := range waiting {
		switch {
		case delivered && w.reply == reply:
			w.deliver(convevents.ByPlugin)
		case delivered || platforms.IsMissing(err):
			w.deliver(convevents.ByUser)
		default:
			w.deliver(convevents.ByExternal)
		}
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
		log.WithFields(log.Fields{"session_id": sessionID, "permission_id": permissionID}).
			Warn("autoapprove: reply source ambiguous after a failed plugin reply; skipping approval audit")
	}
}

// pluginReplyActor reports who gave an observed reply when a plugin's own reply
// is involved, and "" when none is. While that reply is still being sent the
// event is held: deliver gets the actor once the outcome is known.
func (s *Service) pluginReplyActor(sessionID, permissionID, reply string, deliver func(by string)) (by string, held bool) {
	if s == nil {
		return "", false
	}
	s.autoApproveMu.Lock()
	defer s.autoApproveMu.Unlock()
	status := s.autoApprove[autoApproveKey(sessionID, permissionID)]
	switch {
	case status == nil || !status.pluginReply:
		return "", false
	case status.aiResponseInFlight:
		status.heldReplies = append(status.heldReplies, heldReply{reply: reply, deliver: deliver})
		return "", true
	case reply == status.expectedAIReply:
		return convevents.ByPlugin, false
	}
	return "", false
}
