package worktreecleanup

import (
	"context"
	"fmt"

	"github.com/ocman/ocman/internal/conversationread"
	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/sessioncatalog"
	"github.com/ocman/ocman/internal/statev2"
)

// StoredSessions reads this machine's sessions from ocman's own databases. It
// never asks a platform, so sessions of one that was removed still count.
type StoredSessions struct {
	History *statev2.DB
	Catalog *sessioncatalog.Store
	Owner   string
	// Halts returns the last halt per session, by canonical or legacy native ID.
	Halts func(context.Context) (map[string]int64, error)
	// Connection names the connection a source belongs to, or "" for none.
	Connection func(ctx context.Context, platform, source string) (string, error)
}

// StoredSession is a session with its archive namespace and routing key.
type StoredSession struct {
	db.Session
	Platform, Route string
}

// Read returns every session of the owner, native children included. connected
// reports whether a routing key has a running adapter.
func (r *StoredSessions) Read(ctx context.Context, connected func(route string) bool) ([]StoredSession, error) {
	instances, err := r.History.SessionInstances(ctx, r.Owner)
	if err != nil {
		return nil, err
	}
	halts, err := r.Halts(ctx)
	if err != nil {
		return nil, err
	}
	var out []StoredSession
	for _, instance := range instances {
		route, err := r.route(ctx, instance, connected)
		if err != nil {
			return nil, err
		}
		rows, err := r.instance(ctx, instance, halts, connected(route))
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			out = append(out, StoredSession{Session: row, Platform: instance.Platform, Route: route})
		}
	}
	return out, nil
}

func (r *StoredSessions) route(ctx context.Context, instance statev2.Instance, connected func(string) bool) (string, error) {
	id, err := r.Connection(ctx, instance.Platform, instance.SourceKey)
	if err != nil {
		return "", err
	}
	// Without named connections the adapter is registered under its platform.
	if id == "" || !connected(id) && connected(instance.Platform) {
		return instance.Platform, nil
	}
	return id, nil
}

// instance must derive the same activity times as the adapters' stored reads:
// a changed time restarts a session's grace period.
func (r *StoredSessions) instance(ctx context.Context, instance statev2.Instance, halts map[string]int64, connected bool) ([]db.Session, error) {
	summaries, err := r.History.MaintenanceSummaries(ctx, instance.ID)
	if err != nil {
		return nil, err
	}
	parents, err := r.History.SessionParents(ctx, instance.ID)
	if err != nil {
		return nil, err
	}
	ids := make([]string, len(summaries))
	for i, summary := range summaries {
		ids[i] = summary.SessionID
	}
	identities, err := r.Catalog.GetMany(ctx, ids)
	if err != nil {
		return nil, err
	}
	observations := map[string]statev2.SidebarObservation{}
	if connected {
		if observations, err = r.History.LastSidebarObservations(ctx, instance); err != nil {
			return nil, err
		}
	}
	permissions, questions := map[string]bool{}, map[string]bool{}
	for id, seen := range observations {
		permissions[id], questions[id] = seen.PendingPermission, seen.PendingQuestion
	}
	permissions, questions = platforms.BubblePromptSessions(permissions, parents), platforms.BubblePromptSessions(questions, parents)

	rows := make([]db.Session, 0, len(summaries))
	halted := map[string]int64{}
	for _, summary := range summaries {
		identity, ok := identities[summary.SessionID]
		if !ok || identity.Purged || identity.CreationState != sessioncatalog.Ready {
			continue
		}
		if identity.OwnerID != r.Owner || identity.Platform != instance.Platform || identity.SourceKey != instance.SourceKey {
			return nil, fmt.Errorf("session %s belongs to another source", summary.SessionID)
		}
		row := conversationread.Summary(summary, instance.Platform, &platforms.ConversationHead{DirectoryDefaults: true})
		if summary.ReadFormat > 0 && summary.ReadFormat < statev2.SourceHierarchyReadFormat {
			row.SourceChild = identity.NativeParentID != ""
		}
		if seen, ok := observations[row.ID]; ok {
			row.Status = conversationread.InferredStatus(summary)
			platforms.OverlaySessionObservation(&row, &platforms.LiveState{Status: seen.Status, ResetsAt: seen.ResetsAt,
				PendingPermission: seen.PendingPermission, PendingQuestion: seen.PendingQuestion,
				BackgroundTaskCount: seen.BackgroundTasks, BackgroundServiceCount: seen.BackgroundServices}, true)
		}
		row.PendingPermission = row.PendingPermission || permissions[row.ID]
		row.PendingQuestion = row.PendingQuestion || questions[row.ID]
		if !connected && row.Status == db.StatusWaiting {
			// Its platform is gone, so there is no next message to wait for.
			row.Status = db.StatusDone
		}
		at := halts[row.ID]
		if identity.LegacyKeys {
			at = max(at, halts[identity.NativeID])
		}
		if at != 0 {
			halted[row.ID] = max(halted[row.ID], at)
			for root := range platforms.BubblePromptSessions(map[string]bool{row.ID: true}, parents) {
				halted[root] = max(halted[root], at)
			}
		}
		rows = append(rows, row)
	}
	for i := range rows {
		rows[i].LastHaltAt = halted[rows[i].ID]
	}
	return rows, nil
}
