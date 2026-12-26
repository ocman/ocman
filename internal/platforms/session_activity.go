package platforms

import (
	"context"
	"errors"
)

// SessionActivityReader reads when a session or one of its direct subagents
// last changed, in Unix milliseconds. A parent waiting on a subagent does not
// change itself. The read is bounded to that family.
type SessionActivityReader interface {
	SessionActivity(context.Context, string) (int64, error)
}

// ReadSessionActivity prefers the bounded read. Only an adapter without one
// falls back to its session list, which may leave out subagents.
func ReadSessionActivity(ctx context.Context, p Platform, id string) (int64, error) {
	if reader, ok := p.(SessionActivityReader); ok {
		at, err := reader.SessionActivity(ctx, id)
		if !errors.Is(err, ErrUnsupported) {
			return at, err
		}
	}
	rows, err := p.Sessions(ctx, "", 0)
	if err != nil {
		return 0, err
	}
	var at int64
	for _, row := range rows {
		if row.ID == id || row.ParentID == id {
			at = max(at, row.TimeUpdated)
		}
	}
	return at, nil
}
