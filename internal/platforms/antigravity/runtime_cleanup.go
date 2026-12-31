package antigravity

import (
	"context"
	"slices"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	acpbackend "github.com/ocman/ocman/internal/platforms/acp/backend"
	"github.com/ocman/ocman/internal/platforms/provider"
)

var _ platforms.WorktreeRuntimeReader = (*Platform)(nil)

// WorktreeRuntimeSessions is a safety inventory, not the display list. It reads
// both native stores, Ocman's own session bindings and running supervisors, and
// starts neither the CLI nor a supervisor. A conversation is listed once per
// directory it can use, its own first.
func (p *Platform) WorktreeRuntimeSessions(ctx context.Context) ([]db.Session, error) {
	r := p.runtime
	if r == nil {
		return nil, platforms.ErrHistoryUnavailable
	}
	bound, err := acpbackend.ManagedSessions(ID, r.stateDir, r.root)
	if err != nil {
		return nil, err
	}
	live, err := provider.SupervisorSessions(ctx, ID, &r.slot, r.manager.State, r.manager.Runtime)
	if err != nil {
		return nil, err
	}
	rows := slices.Concat(live, bound) // live rows carry the current state
	fresh, err := r.privateStoreFresh(ctx)
	if err != nil {
		return nil, err
	}
	if !fresh {
		saved, err := p.owned.WorkspaceSessions(ctx)
		if err != nil {
			return nil, err
		}
		rows = append(rows, saved...)
	}
	identity, err := p.external.HistoryIdentity(ctx)
	if err != nil {
		return nil, err
	}
	if fresh, err = r.externalStoreFresh(ctx, identity); err != nil {
		return nil, err
	}
	if !fresh {
		saved, err := p.external.WorkspaceSessions(ctx)
		if err != nil {
			return nil, err
		}
		rows = append(rows, saved...)
	}
	type use struct{ id, dir string }
	seen := make(map[use]bool, len(rows))
	return slices.DeleteFunc(rows, func(row db.Session) bool {
		key := use{row.ID, row.Directory}
		if seen[key] {
			return true
		}
		seen[key] = true
		return false
	}), nil
}

// WorktreeRuntimeLifecycle reports the session's own directory and state.
func (p *Platform) WorktreeRuntimeLifecycle(ctx context.Context, id string) (db.SessionLifecycle, error) {
	rows, err := p.WorktreeRuntimeSessions(ctx)
	if err != nil {
		return db.SessionLifecycle{}, err
	}
	i := slices.IndexFunc(rows, func(row db.Session) bool { return row.ID == id })
	if i < 0 {
		return db.SessionLifecycle{}, platforms.ErrNotFound
	}
	life, err := p.SessionLifecycle(ctx, id)
	if err != nil {
		return db.SessionLifecycle{}, err
	}
	out := db.SessionLifecycle{Directory: rows[i].Directory, Status: life.Status, LatestMessageID: life.LatestMessageID,
		LatestMessageCreated: life.LatestMessageCreated, LatestMessageRole: life.LatestMessageRole}
	return provider.MergeWorktreeRuntimeLifecycle(out, id, rows[i:i+1], ID, false)
}
