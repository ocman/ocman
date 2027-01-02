package worktreecleanup

import (
	"context"
	"fmt"
	"maps"
	"slices"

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
	halts, err := r.Halts(ctx)
	if err != nil {
		return nil, err
	}
	return r.read(ctx, connected, func(ctx context.Context, instance statev2.Instance) (instanceSessions, error) {
		return r.all(ctx, instance, halts)
	})
}

// ReadIn returns the sessions of Read whose stored directory uses accepts. It
// reads their history only, so it suits a check of one checkout under its lease.
// It fails whenever Read would: a session elsewhere with a broken identity still
// means that the owner's inventory cannot be trusted.
func (r *StoredSessions) ReadIn(ctx context.Context, connected func(route string) bool, uses func(directory string) bool) ([]StoredSession, error) {
	halts, err := r.Halts(ctx)
	if err != nil {
		return nil, err
	}
	halted := make([]string, 0, len(halts))
	for id := range halts {
		halted = append(halted, id)
	}
	return r.read(ctx, connected, func(ctx context.Context, instance statev2.Instance) (instanceSessions, error) {
		return r.in(ctx, instance, halts, halted, uses)
	})
}

func (r *StoredSessions) read(ctx context.Context, connected func(string) bool, load func(context.Context, statev2.Instance) (instanceSessions, error)) ([]StoredSession, error) {
	instances, err := r.History.SessionInstances(ctx, r.Owner)
	if err != nil {
		return nil, err
	}
	var out []StoredSession
	for _, instance := range instances {
		route, err := r.route(ctx, instance, connected)
		if err != nil {
			return nil, err
		}
		sessions, err := load(ctx, instance)
		if err != nil {
			return nil, err
		}
		rows, err := r.rows(ctx, instance, sessions, connected(route))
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

// instanceSessions is what one source contributes to a read.
type instanceSessions struct {
	summaries  []statev2.SessionSummary
	identities map[string]sessioncatalog.Session
	// halts holds the last halt of every published session in the instance, also
	// of those that are not in summaries: they can bubble up to one that is.
	halts map[string]int64
	// parents returns the native parents of these sessions and their ancestors.
	parents func(ids []string) (map[string]string, error)
}

func published(identity sessioncatalog.Session) bool {
	return !identity.Purged && identity.CreationState == sessioncatalog.Ready
}

func wrongSource(id string) error { return fmt.Errorf("session %s belongs to another source", id) }

func haltOf(identity sessioncatalog.Session, halts map[string]int64) int64 {
	at := halts[identity.ID]
	if identity.LegacyKeys {
		at = max(at, halts[identity.NativeID])
	}
	return at
}

func (r *StoredSessions) belongs(identity sessioncatalog.Session, instance statev2.Instance) bool {
	return identity.OwnerID == r.Owner && identity.Platform == instance.Platform && identity.SourceKey == instance.SourceKey
}

func (r *StoredSessions) all(ctx context.Context, instance statev2.Instance, halts map[string]int64) (instanceSessions, error) {
	var out instanceSessions
	var err error
	if out.summaries, err = r.History.MaintenanceSummaries(ctx, instance.ID); err != nil {
		return out, err
	}
	parents, err := r.History.SessionParents(ctx, instance.ID)
	if err != nil {
		return out, err
	}
	out.parents = func([]string) (map[string]string, error) { return parents, nil }
	ids := make([]string, len(out.summaries))
	for i, summary := range out.summaries {
		ids[i] = summary.SessionID
	}
	if out.identities, err = r.Catalog.GetMany(ctx, ids); err != nil {
		return out, err
	}
	out.halts = map[string]int64{}
	for id, identity := range out.identities {
		if !published(identity) {
			continue
		}
		if !r.belongs(identity, instance) {
			return out, wrongSource(id)
		}
		if at := haltOf(identity, halts); at != 0 {
			out.halts[id] = at
		}
	}
	return out, nil
}

func (r *StoredSessions) in(ctx context.Context, instance statev2.Instance, halts map[string]int64, halted []string, uses func(string) bool) (instanceSessions, error) {
	var out instanceSessions
	var err error
	if out.summaries, err = r.History.MaintenanceSummariesIn(ctx, instance.ID, uses); err != nil {
		return out, err
	}
	out.parents = func(ids []string) (map[string]string, error) { return r.History.SessionAncestry(ctx, instance.ID, ids) }
	source := sessioncatalog.Source{OwnerID: r.Owner, Platform: instance.Platform, SourceKey: instance.SourceKey}
	if err := r.verifySource(ctx, instance, source, out); err != nil || len(out.summaries) == 0 {
		return out, err
	}
	ids := make([]string, len(out.summaries))
	for i, summary := range out.summaries {
		ids[i] = summary.SessionID
	}
	if out.identities, err = r.Catalog.GetMany(ctx, ids); err != nil {
		return out, err
	}
	for id, identity := range out.identities {
		// Repeated for these sessions, which may have arrived after the check above.
		if published(identity) && !r.belongs(identity, instance) {
			return out, wrongSource(id)
		}
	}
	out.halts, err = r.haltsIn(ctx, instance, source, halts, halted)
	return out, err
}

// verifySource fails when any session of the instance belongs to another source.
func (r *StoredSessions) verifySource(ctx context.Context, instance statev2.Instance, source sessioncatalog.Source, sessions instanceSessions) error {
	ids, err := r.History.SessionIDs(ctx, instance.ID)
	if err != nil {
		return err
	}
	other, err := r.Catalog.BoundElsewhere(ctx, source, ids)
	if err != nil {
		return err
	}
	// Sessions that their source deleted do not count.
	present, err := sessions.parents(other)
	if err != nil {
		return err
	}
	for _, id := range other {
		if _, ok := present[id]; ok {
			return wrongSource(id)
		}
	}
	return nil
}

// haltsIn starts at the halts, which are few, instead of at every session.
func (r *StoredSessions) haltsIn(ctx context.Context, instance statev2.Instance, source sessioncatalog.Source, halts map[string]int64, halted []string) (map[string]int64, error) {
	canonical, err := r.Catalog.GetMany(ctx, halted)
	if err != nil {
		return nil, err
	}
	native, err := r.Catalog.FindBindings(ctx, source, halted)
	if err != nil {
		return nil, err
	}
	out := map[string]int64{}
	for _, identities := range []map[string]sessioncatalog.Session{canonical, native} {
		for _, identity := range identities {
			if !published(identity) || !r.belongs(identity, instance) {
				continue
			}
			if at := haltOf(identity, halts); at != 0 {
				out[identity.ID] = at
			}
		}
	}
	// A halt counts only while its session is still in the history.
	present, err := r.History.SessionAncestry(ctx, instance.ID, slices.Collect(maps.Keys(out)))
	if err != nil {
		return nil, err
	}
	maps.DeleteFunc(out, func(id string, _ int64) bool { _, ok := present[id]; return !ok })
	return out, nil
}

// rows must derive the same activity times as the adapters' stored reads:
// a changed time restarts a session's grace period.
func (r *StoredSessions) rows(ctx context.Context, instance statev2.Instance, sessions instanceSessions, connected bool) ([]db.Session, error) {
	observations := map[string]statev2.SidebarObservation{}
	if connected {
		var err error
		if observations, err = r.History.LastSidebarObservations(ctx, instance); err != nil {
			return nil, err
		}
	}
	// Only now, so unreadable observations fail a read without matches too.
	if len(sessions.summaries) == 0 {
		return nil, nil
	}
	permissions, questions := map[string]bool{}, map[string]bool{}
	bubbling := slices.Collect(maps.Keys(sessions.halts))
	for id, seen := range observations {
		permissions[id], questions[id] = seen.PendingPermission, seen.PendingQuestion
		if seen.PendingPermission || seen.PendingQuestion {
			bubbling = append(bubbling, id)
		}
	}
	parents, err := sessions.parents(bubbling)
	if err != nil {
		return nil, err
	}
	permissions, questions = platforms.BubblePromptSessions(permissions, parents), platforms.BubblePromptSessions(questions, parents)
	halted := maps.Clone(sessions.halts)
	for id, at := range sessions.halts {
		for root := range platforms.BubblePromptSessions(map[string]bool{id: true}, parents) {
			halted[root] = max(halted[root], at)
		}
	}

	rows := make([]db.Session, 0, len(sessions.summaries))
	for _, summary := range sessions.summaries {
		identity, ok := sessions.identities[summary.SessionID]
		if !ok || !published(identity) {
			continue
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
		row.LastHaltAt = halted[row.ID]
		rows = append(rows, row)
	}
	return rows, nil
}
