package autoapprove

import (
	"context"
	"errors"

	"github.com/ocman/ocman/internal/platforms"
)

var errReviewerOptOut = errors.New("auto-approve is off")

// Only the provider reply holds the settings gate. Audit writes and prompt
// notifications must never hold up an owner setting change.
func (s *Service) sendSafeReply(ctx context.Context, reviewer []context.Context, platformID platforms.ID, adapter platforms.Platform, req platforms.RespondPermissionRequest) (bool, error) {
	send := func() (bool, error) {
		s.beginAIResponse(req.SessionID, req.PermissionID)
		return true, adapter.RespondPermission(ctx, req)
	}
	if len(reviewer) == 0 {
		return send()
	}
	admission, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(reviewer[0], cancel)
	defer stop()
	if store, ok := s.deps.Store.(interface {
		LockAutoApprove(context.Context) (func(), error)
	}); ok {
		unlock, err := store.LockAutoApprove(admission)
		if err != nil {
			return false, err
		}
		defer unlock()
	}
	if err := reviewer[0].Err(); err != nil {
		return false, err
	}
	if !s.effectiveOptIn(admission, platformID, req.SessionID) {
		return false, errReviewerOptOut
	}
	return send()
}
