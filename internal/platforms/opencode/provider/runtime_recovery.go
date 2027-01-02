package opencode

import (
	"context"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
)

var _ platforms.WorktreeRuntimeReader = (*Adapter)(nil)

// WorktreeRuntimeSessions lists sessions without their creation times, which are
// slow to read for a whole OpenCode database.
func (a *Adapter) WorktreeRuntimeSessions(ctx context.Context) ([]db.Session, error) {
	if a.db == nil {
		return nil, platforms.ErrNotFound
	}
	return a.db.GetSessionLocations(ctx)
}

func (a *Adapter) WorktreeRuntimeLifecycle(ctx context.Context, id string) (db.SessionLifecycle, error) {
	return a.GetSessionLifecycle(ctx, id)
}

func (a *Adapter) GetSessionIdentities(ctx context.Context) ([]db.Session, error) {
	if a.db == nil {
		return nil, platforms.ErrNotFound
	}
	return a.db.GetSessionIdentities(ctx)
}

func (a *Adapter) GetSessionLifecycle(ctx context.Context, id string) (db.SessionLifecycle, error) {
	if a.db == nil {
		return db.SessionLifecycle{}, platforms.ErrNotFound
	}
	return a.db.GetSessionLifecycle(ctx, id)
}
