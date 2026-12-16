package platforms

import (
	"context"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/sessioncompaction"
	"github.com/ocman/ocman/internal/sessionfailure"
	"github.com/ocman/ocman/internal/sessionplan"
	"github.com/ocman/ocman/internal/sessionusage"
)

// SessionEventSink receives live lifecycle events from any adapter. The
// adapter updates its own live status before invoking these callbacks, so
// subsequent session and lifecycle reads agree with the event. ResetsAt is
// Unix milliseconds, zero when unknown. Idle means a completed turn, never
// a rate-limited turn. Platform is the full owner-qualified adapter ID.
type SessionEventSink struct {
	OnTurnFailure func(context.Context, string, sessionfailure.Failure) error
	OnCompaction  func(context.Context, string, sessioncompaction.Patch) error
	// OnReportedUsage commits the snapshot before the provider cursor advances.
	OnReportedUsage            func(context.Context, string, sessionusage.ReportedUsage) error
	OnSessionPlan              func(context.Context, string, sessionplan.Change) error
	OnSessionPlanChanged       func(platform, sessionID string)
	OnSessionStatus            func(platform, sessionID string, status db.SessionStatus, resetsAt int64)
	OnSessionIdle              func(platform, sessionID string)
	OnSessionBackgroundChanged func(platform, sessionID string)
	// OnSidebarChanged follows a committed observation checkpoint, including
	// generation/disconnection changes. It is not a foreground idle edge.
	OnSidebarChanged func(platform, sessionID string)
}

// SessionEventSource is implemented by adapters that produce lifecycle events.
// The sink is installed before starting their event stream.
type SessionEventSource interface {
	SetSessionEventSink(SessionEventSink)
}

func (s SessionEventSink) forRoute(id ID) SessionEventSink {
	if record := s.OnTurnFailure; record != nil {
		s.OnTurnFailure = func(ctx context.Context, _ string, f sessionfailure.Failure) error {
			return record(ctx, string(id), f)
		}
	}
	return s
}
