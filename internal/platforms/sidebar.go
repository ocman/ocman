package platforms

import (
	"context"

	"github.com/ocman/ocman/internal/db"
)

// SidebarQuery selects compact browsing metadata, never accounting summaries.
type SidebarQuery struct {
	Directory        string
	Since            int64
	Limit, Offset    int
	Origin, OriginID string
	IncludeIDs       []string `json:",omitempty"`
	// Sticky extends a bounded first page with every row that must stay
	// visible regardless of recency: pinned, snoozed, busy, background work,
	// pending prompts and IncludeIDs. Older owners ignore it.
	Sticky bool `json:",omitempty"`
	// StickyIDs are further identities a sticky page keeps, such as sessions
	// with application background work the owner's SQL cannot see. Unlike
	// IncludeIDs they never bypass visibility filters.
	StickyIDs []string `json:",omitempty"`
	// CleanupInventory uses the local, unbounded inventory for idle cleanup. It
	// fills only ID, ParentID, Title, Directory, TimeUpdated and the live status
	// fields, in no particular order, and cannot be combined with other filters.
	// Browser visibility exceptions do not apply to this inventory.
	CleanupInventory bool `json:"-"`
}

type SidebarReader interface {
	SidebarSessions(context.Context, SidebarQuery) ([]db.Session, error)
}

// SidebarSessionReader supplies a committed compact row for event fan-out,
// without loading a conversation or an entire session inventory.
type SidebarSessionReader interface {
	SidebarSession(context.Context, string) (*db.Session, error)
}

type RunningSessionCounter interface {
	RunningSessionCount(context.Context, SidebarQuery) (int, error)
}

type RunningSessionGroupCounter interface {
	RunningSessionCountFor(context.Context, []SidebarSource, SidebarQuery) (int, error)
}

// SidebarGroupReader combines the owner's enabled local platforms in one query.
type SidebarSource struct {
	Owner, Platform, Source, Generation string
	RoutingKey                          string
	Scoped                              bool
	Sources                             []string
}
type SidebarGroupReader interface {
	SidebarSource(context.Context) (SidebarSource, error)
	SidebarSessionsFor(context.Context, []SidebarSource, SidebarQuery) ([]db.Session, error)
}

// CachedSessionObserver copies event-maintained observations without RPCs,
// native history reads, directory discovery or lifecycle side effects.
type CachedSessionObserver interface {
	CachedSessionObservations() map[string]LiveState
}

// SessionObservationReader returns an owner-ID-keyed snapshot for maintenance.
// An incomplete live bootstrap returns an error rather than an empty snapshot.
type SessionObservationReader interface {
	SessionObservations(context.Context, []string) (map[string]LiveState, error)
}

// SessionObservationReadiness fences destructive selection until native status
// and prompt caches have been seeded. The bool reports a live source whose
// canonical background snapshot must also be bootstrapped. It never launches.
type SessionObservationReadiness interface {
	SessionObservationsReady(context.Context) (bool, error)
}

// CachedSessionAvailability reports whether this source can accept a new turn.
// It is separate from the event stream's authority to establish busy status.
type CachedSessionAvailability interface{ CachedSessionAvailable() bool }

// SessionAccess is whether one session can accept a new turn.
type SessionAccess int

const (
	SessionWritable SessionAccess = iota
	// SessionUnavailable accepts turns once its runtime can start.
	SessionUnavailable
	// SessionReadOnly never accepts turns from Ocman, such as a conversation
	// another client owns.
	SessionReadOnly
)

// SessionAccessReader reports one session's access, for sources whose
// retained history includes sessions they can never write to. It never
// launches or resumes execution.
type SessionAccessReader interface {
	SessionAccess(ctx context.Context, id string) (SessionAccess, error)
}
