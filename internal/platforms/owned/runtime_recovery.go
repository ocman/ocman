package owned

import (
	"context"
	"database/sql"
	"errors"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/sessioncatalog"
)

func (a *Adapter) GetSessionIdentities(ctx context.Context) ([]db.Session, error) {
	if err := a.checkSource(ctx); err != nil {
		return nil, err
	}
	reader, ok := a.runtimeReader()
	if !ok {
		return nil, platforms.ErrUnsupported
	}
	rows, err := reader.GetSessionIdentities(ctx)
	if err != nil {
		return nil, err
	}
	ids := make([]string, len(rows))
	for i, row := range rows {
		ids[i] = row.ID
	}
	known, err := a.store.FindBindings(ctx, a.catalogSource(), ids)
	if err != nil {
		return nil, err
	}
	out := make([]db.Session, 0, len(rows))
	for _, row := range rows {
		bound, ok := known[row.ID]
		if !ok {
			identity, err := a.withCreationTime(ctx, row)
			if err != nil {
				return nil, err
			}
			if err := a.importRows(ctx, []db.Session{identity}); err != nil {
				return nil, err
			}
			bound, err = a.store.FindBinding(ctx, a.binding(row.ID))
			if errors.Is(err, sessioncatalog.ErrNotFound) {
				return nil, sessioncatalog.ErrCreating
			}
		}
		if err != nil {
			return nil, err
		}
		if bound.Purged || bound.CreationState == sessioncatalog.CreationFailed {
			continue
		}
		row.ID, row.ParentID, row.Platform = bound.ID, bound.ParentID, string(a.ID())
		out = append(out, row)
	}
	if err := a.checkSource(ctx); err != nil {
		return nil, err
	}
	return out, nil
}

// withCreationTime completes a listed session before it is bound, because an agent
// may leave the creation time out of its list. A session that the probe doesn't
// find is still bound as listed, so it keeps protecting its checkout.
func (a *Adapter) withCreationTime(ctx context.Context, row db.Session) (db.Session, error) {
	probe, ok := a.native.(platforms.SessionIdentityProbe)
	if row.TimeCreated != 0 || !ok {
		return row, nil
	}
	metadata, err := probe.SessionIdentityMetadata(ctx, row.ID)
	if err != nil && !errors.Is(err, platforms.ErrNotFound) {
		return row, err
	}
	if err == nil && metadata != nil && metadata.ID == row.ID {
		row.TimeCreated = metadata.TimeCreated
	}
	return row, nil
}

// This is persisted evidence, not runtime execution. It remains readable during
// creation configuration, but cannot cross owners or reactivate purged sessions.
func (a *Adapter) GetSessionLifecycle(ctx context.Context, id string) (db.SessionLifecycle, error) {
	if !sessioncatalog.IsID(id) {
		return db.SessionLifecycle{}, sessioncatalog.ErrInvalid
	}
	if err := a.checkSource(ctx); err != nil {
		return db.SessionLifecycle{}, err
	}
	bound, err := a.store.Get(ctx, id)
	if err != nil {
		return db.SessionLifecycle{}, err
	}
	if bound.OwnerID != a.owner || bound.Platform != string(a.ID()) || bound.SourceKey != a.source.SourceKey {
		return db.SessionLifecycle{}, platforms.ErrHistoryUnavailable
	}
	if bound.Purged {
		return db.SessionLifecycle{}, sql.ErrNoRows
	}
	if bound.NativeID == "" {
		return db.SessionLifecycle{}, sessioncatalog.ErrCreating
	}
	reader, ok := a.runtimeReader()
	if !ok {
		return db.SessionLifecycle{}, platforms.ErrUnsupported
	}
	lifecycle, err := reader.GetSessionLifecycle(ctx, bound.NativeID)
	if err != nil {
		return db.SessionLifecycle{}, err
	}
	if err := a.checkSource(ctx); err != nil {
		return db.SessionLifecycle{}, err
	}
	return lifecycle, nil
}

func (a *Adapter) runtimeReader() (platforms.RuntimeSessionReader, bool) {
	if reader, ok := a.native.(platforms.WorktreeRuntimeReader); ok {
		return worktreeRuntimeReader{reader}, true
	}
	reader, ok := a.native.(platforms.RuntimeSessionReader)
	return reader, ok
}

type worktreeRuntimeReader struct {
	platforms.WorktreeRuntimeReader
}

func (r worktreeRuntimeReader) GetSessionIdentities(ctx context.Context) ([]db.Session, error) {
	return r.WorktreeRuntimeSessions(ctx)
}

func (r worktreeRuntimeReader) GetSessionLifecycle(ctx context.Context, id string) (db.SessionLifecycle, error) {
	return r.WorktreeRuntimeLifecycle(ctx, id)
}

// OpenCheckouts is empty for an agent that cannot tell.
func (a *Adapter) OpenCheckouts(ctx context.Context) ([]string, error) {
	if reader, ok := a.native.(platforms.OpenCheckoutReader); ok {
		return reader.OpenCheckouts(ctx)
	}
	return nil, nil
}
