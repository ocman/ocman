package sessionhandoff

import (
	"context"
	"errors"
	"net/http"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/module"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/state"
)

type Deps struct {
	Store  *state.DB
	Lookup func(platforms.ID) (platforms.Platform, bool)
	// Retained reads a local segment from stored history when its platform is
	// no longer registered.
	Retained        func(ctx context.Context, platform, id string, limit, offset int) (*platforms.SessionDetail, error)
	RetainedSummary func(ctx context.Context, platform, id string) (*db.Session, error)
	// LocalNotices supplies the same state overlay that remote Session reads carry.
	LocalNotices func(context.Context, string, string, *platforms.SessionDetail)
	Queued       func(context.Context, string, string) (bool, error)
	// Switched runs after a switch commits, naming the conversation, its new
	// platform and its new execution. Conversation-owned state is keyed by the
	// conversation, so nothing moves; this only announces the new execution.
	Switched func(ctx context.Context, root, platform, binding string)
	Create   func(http.ResponseWriter, *http.Request, string, platforms.CreateSessionRequest) (*platforms.CreateSessionResponse, error)
	// Sessions stops the previous platform's work and applies rules.
	Sessions Mutator
	// AutoApprove reads, and with a non-nil enabled sets, a session's
	// auto-approve toggle. overridden is false when the default applies.
	AutoApprove func(ctx context.Context, platform, id string, enabled *bool) (value, overridden bool, err error)
	// QueueChanged announces that a session's held follow-ups changed.
	QueueChanged func(ctx context.Context, platform, id string)
}

func (*Module) Name() string { return "sessionhandoff" }

// Routes registers nothing: a platform switch happens on send, through
// POST /api/session/{id}/message with switchTo.
func (*Module) Routes(module.Router) {}

// ErrRetired refuses work for an execution the conversation switched away from.
var ErrRetired = errors.New("platform changed; this execution no longer belongs to the conversation")

type contextKey struct{}

func WithSegment(ctx context.Context, a Segment) context.Context {
	return context.WithValue(ctx, contextKey{}, a)
}
func Current(ctx context.Context) Segment { a, _ := ctx.Value(contextKey{}).(Segment); return a }

// settled reports whether an execution has nothing running, pending or held.
func (m *Module) settled(ctx context.Context, route string, d *platforms.SessionDetail) (bool, error) {
	if d == nil || d.Session == nil {
		return false, nil
	}
	row := d.Session
	if row.Status == db.StatusBusy || row.PendingPermission || row.PendingQuestion || row.BackgroundTaskCount > 0 || row.BackgroundServiceCount > 0 {
		return false, nil
	}
	held, err := m.Queued(ctx, route, row.ID)
	return !held && err == nil, err
}
