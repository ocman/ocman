package sessionsvc

import (
	"context"

	"github.com/ocman/ocman/internal/platforms"
)

// StopNativeWork stops platform-owned work for a session, such as schedules
// a platform switch must end. Like Abort it holds only the worktree activity
// lease, so a stop can settle admitted work during a drain. A platform
// without a controller runs no native work, so only naming work fails.
func (s *Service) StopNativeWork(ctx context.Context, platformID, sessionID string, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	ctx, p, finish, err := s.resolveActivity(ctx, sessionID, platformID)
	if err != nil {
		return err
	}
	defer finish()
	controller, ok := p.(platforms.NativeWorkController)
	if !ok {
		return platforms.ErrUnsupported
	}
	return controller.StopNativeWork(ctx, sessionID, ids)
}
