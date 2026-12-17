package owned

import (
	"context"
	"errors"
	"sort"
	"time"

	"github.com/google/uuid"
	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/module"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/sessioncatalog"
	"github.com/ocman/ocman/internal/sidebar"
	"github.com/ocman/ocman/internal/statev2"
	log "github.com/sirupsen/logrus"
)

func (a *Adapter) sidebarScope() sidebar.Scope {
	sources := make([]string, 0, len(a.readSources))
	for source := range a.readSources {
		sources = append(sources, source)
	}
	sort.Strings(sources)
	return sidebar.Scope{Owner: a.owner, Platform: a.source.Platform, Source: a.source.SourceKey, Generation: a.sidebarGeneration, Scoped: a.sourceScoped, Sources: sources}
}

func (a *Adapter) openSidebar(ctx context.Context) (*sidebar.Reader, error) {
	a.sidebarMu.Lock()
	defer a.sidebarMu.Unlock()
	if a.sidebarReader != nil {
		return a.sidebarReader, nil
	}
	core, err := a.store.FilePath(ctx)
	if err != nil {
		return nil, err
	}
	r, err := sidebar.OpenLive(a.history.FilePath(), core, a.history.SidebarLiveJSON)
	if err != nil {
		return nil, err
	}
	r.WithArchiveResurfaceMode(a.sidebarArchiveMode)
	a.sidebarGeneration = uuid.NewString()
	if a.source.SourceKey != "" {
		if err := a.history.BeginSidebarGeneration(ctx, a.observationScope(), a.sidebarGeneration); err != nil {
			_ = r.Close()
			return nil, err
		}
	}
	a.sidebarReader = r
	return r, nil
}

func (a *Adapter) SidebarSessions(ctx context.Context, q platforms.SidebarQuery) ([]db.Session, error) {
	r, err := a.openSidebar(ctx)
	if err != nil {
		return nil, err
	}
	return r.Sessions(ctx, a.sidebarScope(), q)
}

func (a *Adapter) SidebarSource(ctx context.Context) (platforms.SidebarSource, error) {
	if _, err := a.openSidebar(ctx); err != nil {
		return platforms.SidebarSource{}, err
	}
	s := a.sidebarScope()
	return platforms.SidebarSource{Owner: s.Owner, Platform: s.Platform, Source: s.Source, Generation: s.Generation, Scoped: s.Scoped, Sources: s.Sources}, nil
}

func (a *Adapter) SidebarSessionsFor(ctx context.Context, sources []platforms.SidebarSource, q platforms.SidebarQuery) ([]db.Session, error) {
	r, err := a.openSidebar(ctx)
	if err != nil {
		return nil, err
	}
	scopes := make([]sidebar.Scope, 0, len(sources))
	for _, s := range sources {
		if s.Owner != a.owner {
			return nil, platforms.ErrHistoryUnavailable
		}
		scopes = append(scopes, sidebar.Scope{Owner: s.Owner, Platform: s.Platform, Source: s.Source, Generation: s.Generation, Scoped: s.Scoped, Sources: s.Sources, RoutingKey: s.RoutingKey})
	}
	return r.SessionsFor(ctx, scopes, q)
}

func (a *Adapter) observationScope() statev2.Instance {
	return statev2.Instance{OwnerID: a.owner, Platform: a.source.Platform, SourceKey: a.source.SourceKey}
}

// SidebarModule owns observation persistence and the read connection lifetime.
// Its worker copies event caches, never transcript listings or supervisor RPCs.
func (a *Adapter) SidebarModule() module.Module { return &sidebarWorker{adapter: a} }

// The worker samples the event cache every sidebarSnapshotInterval so status
// changes reach the sidebar within half a second, but it commits only when the
// observations change. The lease guards against a stalled worker whose last
// checkpoint would otherwise stay live: disconnects, drains and restarts are
// written (or invalidated by a new generation) on the next tick, so the TTL
// only bounds how long a hung worker's state can linger. A 30 s lease renewed
// every 10 s trades that bound (previously 3 s) for one cheap UPDATE per 10 s
// instead of a full replace transaction twice a second.
const (
	sidebarSnapshotInterval = 500 * time.Millisecond
	sidebarLeaseTTL         = 30 * time.Second
	sidebarLeaseRenewEvery  = 10 * time.Second
)

type sidebarWorker struct {
	adapter      *Adapter
	background   map[string][2]int
	observations map[string]statev2.SidebarObservation
	available    bool
	// writtenGeneration identifies the generation last committed;
	// leaseUntil is the lease written with them (0 when unavailable).
	writtenGeneration string
	leaseUntil        time.Time
	// sessions caches native-to-Ocman bindings, which never change once ready.
	sessions map[string]string
	// unresolved holds natives already logged as unresolvable, so a
	// persistent failure is logged once rather than every tick.
	unresolved map[string]bool
}

func (w *sidebarWorker) Name() string       { return "sidebar-" + string(w.adapter.ID()) }
func (*sidebarWorker) Routes(module.Router) {}
func (w *sidebarWorker) Start(ctx context.Context) error {
	_, err := w.adapter.openSidebar(ctx)
	if ctx.Err() != nil {
		return nil
	}
	return err
}
func (w *sidebarWorker) Close(ctx context.Context) error {
	a := w.adapter
	a.sidebarMu.Lock()
	defer a.sidebarMu.Unlock()
	if a.sidebarReader == nil {
		return nil
	}
	err := a.sidebarReader.Close()
	a.sidebarReader = nil
	return err
}
func (w *sidebarWorker) Finalize() {
	if err := w.Close(context.Background()); err != nil {
		log.WithError(err).Warn("closing sidebar reader")
	}
}
func (w *sidebarWorker) Run(ctx context.Context) {
	ticker := time.NewTicker(sidebarSnapshotInterval)
	defer ticker.Stop()
	for {
		if ctx.Err() != nil {
			return
		}
		if err := w.snapshot(ctx); err != nil && ctx.Err() == nil {
			log.WithError(err).WithField("platform", w.adapter.ID()).Warn("persisting sidebar observations")
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
func (w *sidebarWorker) snapshot(ctx context.Context) error {
	a := w.adapter
	if a.unavailable != nil || a.source.SourceKey == "" {
		return nil
	}
	observer, ok := a.native.(platforms.CachedSessionObserver)
	if !ok {
		return nil
	}
	liveRows := observer.CachedSessionObservations()
	background, err := a.backgroundSnapshot(ctx)
	if err != nil {
		return err
	}
	now := time.Now()
	leaseUntil := now.Add(sidebarLeaseTTL)
	if source, ok := a.native.(platforms.CachedSessionAvailability); ok && !source.CachedSessionAvailable() {
		leaseUntil = time.Time{}
	}
	w.resolveSessions(ctx, liveRows, background.counts)
	switch {
	case a.sidebarGeneration != w.writtenGeneration || w.observations == nil || !sidebarObservationsEqual(w.observations, w.sessions, liveRows, background.counts) || leaseUntil.IsZero() != w.leaseUntil.IsZero():
		observations := make(map[string]statev2.SidebarObservation, max(len(liveRows), len(background.counts)))
		for native, live := range liveRows {
			if id, ok := w.sessions[native]; ok {
				counts, known := background.counts[native]
				observations[id] = sidebarObservation(live, counts, known)
			}
		}
		for native, counts := range background.counts {
			if _, present := liveRows[native]; !present {
				if id, ok := w.sessions[native]; ok {
					observations[id] = sidebarObservation(platforms.LiveState{}, counts, true)
				}
			}
		}
		if err := a.history.ReplaceSidebarObservations(ctx, a.observationScope(), a.sidebarGeneration, leaseMillis(leaseUntil), observations); err != nil {
			w.writtenGeneration = ""
			return err
		}
		w.writtenGeneration, w.leaseUntil = a.sidebarGeneration, leaseUntil
		w.publishBackgroundChanges(ctx, observations)
		w.publishSidebarChanges(ctx, observations, !leaseUntil.IsZero())
	case !leaseUntil.IsZero() && w.leaseUntil.Sub(now) < sidebarLeaseTTL-sidebarLeaseRenewEvery:
		if err := a.history.RenewSidebarLease(ctx, a.observationScope(), a.sidebarGeneration, leaseMillis(leaseUntil)); err != nil {
			w.writtenGeneration = ""
			return err
		}
		w.leaseUntil = leaseUntil
	}
	return nil
}

func sidebarObservation(live platforms.LiveState, counts [2]int, known bool) statev2.SidebarObservation {
	if !known {
		counts = [2]int{live.BackgroundTaskCount, live.BackgroundServiceCount}
	}
	return statev2.SidebarObservation{Status: live.Status, ResetsAt: live.ResetsAt, PendingPermission: live.PendingPermission, PendingQuestion: live.PendingQuestion, BackgroundTasks: counts[0], BackgroundServices: counts[1]}
}

// resolveSessions maps newly observed native sessions to their Ocman IDs,
// allocating one for a session the catalogue has not bound yet. Observations
// of a session whose creation is still in flight are retried on the next
// snapshot.
func (w *sidebarWorker) resolveSessions(ctx context.Context, liveRows map[string]platforms.LiveState, background map[string][2]int) {
	if w.sessions == nil {
		w.sessions = map[string]string{}
	}
	var missing []string
	for native := range liveRows {
		if _, ok := w.sessions[native]; !ok {
			missing = append(missing, native)
		}
	}
	for native := range background {
		if _, ok := w.sessions[native]; !ok {
			if _, live := liveRows[native]; !live {
				missing = append(missing, native)
			}
		}
	}
	if len(missing) == 0 {
		return
	}
	// Each native resolves on its own: one that fails is skipped so the
	// other sessions' observations and the lease are still written.
	bound, err := w.adapter.store.FindBindings(ctx, w.adapter.catalogSource(), missing)
	if err != nil {
		log.WithContext(ctx).WithError(err).Warn("sidebar: cannot resolve observed sessions")
		return
	}
	for _, native := range missing {
		row, ok := bound[native]
		var lookup error
		if !ok {
			lookup = sessioncatalog.ErrNotFound
		}
		// Unbound live sessions get an Ocman ID here; an in-flight create is
		// deferred and retried on the next tick.
		row, err := w.adapter.boundHistoryIdentity(ctx, native, row, lookup)
		if errors.Is(err, sessioncatalog.ErrCreating) {
			continue
		}
		if err != nil {
			if w.unresolved == nil {
				w.unresolved = map[string]bool{}
			}
			if !w.unresolved[native] {
				w.unresolved[native] = true
				log.WithContext(ctx).WithError(err).WithField("native_session_id", native).Warn("sidebar: skipping session without an Ocman ID")
			}
			continue
		}
		delete(w.unresolved, native)
		if !historyHidden(row) {
			w.sessions[native] = row.ID
		}
	}
}

// Compare the projected union without allocating, copying native maps or
// encoding JSON just to learn whether a lease renewal is all we need.
func sidebarObservationsEqual(previous map[string]statev2.SidebarObservation, sessions map[string]string, liveRows map[string]platforms.LiveState, background map[string][2]int) bool {
	n := 0
	for native, live := range liveRows {
		id, bound := sessions[native]
		if !bound {
			continue
		}
		n++
		counts, known := background[native]
		if row, ok := previous[id]; !ok || row != sidebarObservation(live, counts, known) {
			return false
		}
	}
	for native, counts := range background {
		if _, present := liveRows[native]; !present {
			id, bound := sessions[native]
			if !bound {
				continue
			}
			n++
			if row, ok := previous[id]; !ok || row != sidebarObservation(platforms.LiveState{}, counts, true) {
				return false
			}
		}
	}
	return n == len(previous)
}

// leaseMillis encodes an unavailable source's zero lease as 0.
func leaseMillis(until time.Time) int64 {
	if until.IsZero() {
		return 0
	}
	return until.UnixMilli()
}
