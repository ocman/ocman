package owned

import (
	"context"
	"errors"

	"github.com/ocman/ocman/internal/conversationread"
	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/sessioncatalog"
)

// Persisted session reads come only from statev2. The native integration
// contributes live observations, never a historical fallback.

func (a *Adapter) Owns(ctx context.Context, id string) bool {
	owns, _ := a.ProbeSessionOwnership(ctx, id)
	return owns
}

// ProbeSessionOwnership separates catalogue read failures from rows that
// don't belong to this adapter or aren't ready to be routed.
func (a *Adapter) ProbeSessionOwnership(ctx context.Context, id string) (bool, error) {
	_, err := a.storedIdentity(ctx, id)
	// storedIdentity uses ErrHistoryUnavailable for a different platform kind.
	if errors.Is(err, platforms.ErrNotFound) || errors.Is(err, platforms.ErrHistoryUnavailable) ||
		errors.Is(err, sessioncatalog.ErrInvalid) || errors.Is(err, sessioncatalog.ErrCreating) {
		return false, nil
	}
	return err == nil, err
}

func (a *Adapter) Sessions(ctx context.Context, directory string, since int64) ([]db.Session, error) {
	rows, err := a.storedSessions(ctx, directory, "")
	return filterStoredSessions(rows, since), err
}

func (a *Adapter) SessionSummary(ctx context.Context, id string) (*db.Session, error) {
	return a.storedSummary(ctx, id)
}

func (a *Adapter) StoredSessionSummary(ctx context.Context, id string) (*db.Session, error) {
	key, err := a.storedKey(ctx, id)
	if err != nil {
		return nil, err
	}
	return conversationread.StoredSummary(ctx, a.history, key, string(a.ID()), a.storedConfig(""))
}

func (a *Adapter) SessionMetadata(ctx context.Context, id string) (*db.Session, error) {
	return a.storedMetadata(ctx, id)
}

func (a *Adapter) Session(ctx context.Context, id string, limit, offset int) (*platforms.SessionDetail, error) {
	return a.storedConversation(ctx, id, limit, offset)
}

func (a *Adapter) SessionChanges(ctx context.Context, id string) (*platforms.SessionChanges, error) {
	return a.storedChanges(ctx, id)
}

func (a *Adapter) SessionInfo(ctx context.Context, id string) (*platforms.SessionInfo, error) {
	info, err := a.storedInfo(ctx, id)
	return a.addSessionObservations(ctx, id, info, err)
}

func (a *Adapter) SessionUsage(ctx context.Context, id string) (map[string]platforms.Usage, error) {
	return a.storedUsage(ctx, id)
}

func (a *Adapter) SessionDescendants(ctx context.Context, id string) ([]string, error) {
	key, err := a.storedKey(ctx, id)
	if err != nil {
		return nil, err
	}
	return a.history.Descendants(ctx, key)
}

func (a *Adapter) SessionsInactiveBefore(ctx context.Context, cutoff int64) ([]db.SessionArchiveCandidate, error) {
	return a.storedInactive(ctx, cutoff)
}

func (a *Adapter) LiveStatus(id string) *platforms.LiveState {
	nativeID, ok := a.liveNative(context.Background(), id)
	if !ok {
		return nil
	}
	return a.native.LiveStatus(nativeID)
}
