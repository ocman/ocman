package grok

import (
	"context"
	"slices"
	"time"

	acp "github.com/coder/acp-go-sdk"
	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	acpbackend "github.com/ocman/ocman/internal/platforms/acp/backend"
	"github.com/ocman/ocman/internal/platforms/provider"
)

// managedSession is Ocman's record of a session it started or claimed, or nil.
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

// startedSessions describes the sessions Ocman recorded as Grok's list would,
// which leaves a session out until its first prompt.
func startedSessions(stateDir, root string) ([]acp.SessionInfo, error) {
	rows, err := acpbackend.ManagedSessions(ID, stateDir, root)
	if err != nil {
		return nil, err
	}
	infos := make([]acp.SessionInfo, 0, len(rows))
	for _, row := range rows {
		created := time.UnixMilli(row.TimeCreated).UTC().Format(time.RFC3339Nano)
		infos = append(infos, acp.SessionInfo{SessionId: acp.SessionId(row.ID), Cwd: row.Directory, UpdatedAt: &created})
	}
	return infos, nil
}

// WorktreeRuntimeSessions is a safety inventory of the sessions Ocman recorded,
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
