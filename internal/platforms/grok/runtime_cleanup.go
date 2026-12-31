package grok

import (
	"context"
	"slices"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	acpbackend "github.com/ocman/ocman/internal/platforms/acp/backend"
	"github.com/ocman/ocman/internal/platforms/provider"
)

// managedSession is Ocman's record of a session it started, or nil.
func (p *Platform) managedSession(id string) (*db.Session, error) {
	if managed, err := p.Managed(id); err != nil || !managed {
		return nil, err
	}
	rows, err := acpbackend.ManagedSessions(ID, p.StateDir, p.Root)
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		if row.ID == id {
			return &row, nil
		}
	}
	return nil, nil
}

// WorktreeRuntimeSessions is a safety inventory of the sessions Ocman started,
// running ones first. It starts neither the CLI nor a supervisor.
func (p *Platform) WorktreeRuntimeSessions(ctx context.Context) ([]db.Session, error) {
	rows, err := p.ManagedSessions(ctx)
	if err != nil {
		return nil, err
	}
	seen := make(map[string]bool, len(rows))
	return slices.DeleteFunc(rows, func(row db.Session) bool {
		known := seen[row.ID]
		seen[row.ID] = true
		return known
	}), nil
}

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
