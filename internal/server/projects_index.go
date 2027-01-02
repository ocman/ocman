package server

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"reflect"
	"slices"
	"sync"
	"time"

	log "github.com/sirupsen/logrus"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/module"
	"github.com/ocman/ocman/internal/remote"
	"github.com/ocman/ocman/internal/telemetry"
)

type projectsIndexState struct {
	mu             sync.RWMutex
	data           []db.ProjectStats
	loaded         bool
	refreshedAt    time.Time
	historyVersion int64

	// directories are the stored directories of the last refresh, before
	// plugin association. A directory outside them skips the interval below.
	// checkedVersion is the history version up to which checkNewProjects has
	// looked for one. At most one check runs; shutdown joins it through checks.
	directories    map[string]struct{}
	checkedVersion int64
	checking       bool
	checks         sync.WaitGroup
	// lookup overrides the changed-directory query. Nil in production.
	lookup func(ctx context.Context, since int64) ([]string, error)
	// startedAt is when the last refresh iteration began. New history starts
	// another one only historyInterval later; trailing is the timer that does
	// so, and wantVersion the newest history version a reader has asked for.
	startedAt       time.Time
	wantVersion     int64
	trailing        *time.Timer
	historyInterval time.Duration // zero uses projectsHistoryInterval

	// running/dirty/done/err implement FR-8's per-owner singleflight
	// with a dirty follow-up: at most one refresh runs, concurrent
	// callers join it, and a request that arrives mid-run causes
	// exactly one follow-up rather than being cleared by the older
	// refresh completing.
	running bool
	dirty   bool
	done    chan struct{}
	err     error

	// fetch overrides the stored project query. Nil in production;
	// tests set it to control timing, failures, and call counts.
	fetch  func() ([]db.ProjectStats, error)
	enrich func(context.Context, []db.ProjectStats) error // nil uses owner-local discovery
}

// projectsIndexTickFn is the refresh body of runProjectsIndexLoop,
// lifted to a package-level variable so tests can inject a panicking
// implementation (FR-11) and assert the loop survives.
var projectsIndexTickFn = func(ctx context.Context, s *Server) {
	if err := s.refreshProjectsIndex(ctx); err != nil {
		module.ReportError(ctx, err)
		log.WithError(err).Warn("refreshing projects index")
	}
}

func (s *Server) runProjectsIndexTick(ctx context.Context) {
	if s.HasDemand("projects") {
		projectsIndexTickFn(ctx, s)
		return
	}
	s.projects.mu.Lock()
	s.projects.dirty = true
	s.projects.mu.Unlock()
}

func (s *Server) runProjectsIndexLoop(ctx context.Context) {
	if !s.hasStoredHistory() && s.projects.fetch == nil {
		return
	}

	module.Every(ctx, "projects-index", projectsScanInterval, s.runProjectsIndexTick)
}

// errProjectsRefreshAborted is reported to waiters when the refresh
// worker unwound through a panic. The panic itself still propagates to
// the caller's module.RunWithRecover; this only keeps waiters from blocking
// forever on a cycle that will never settle.
var errProjectsRefreshAborted = errors.New("projects index refresh aborted")

// refreshProjectsIndex runs one project inventory refresh for this
// owner, singleflighted with a dirty follow-up (FR-8).
//
// The first caller starts a bounded server-lifetime worker; every caller
// waits independently and receives its result. Because a
// joining caller may have observed state the running query already read
// past, joining also marks the cycle dirty, which makes the driver run
// exactly one follow-up query afterwards — a request is never silently
// cleared by the completion of an older refresh. A failed cycle keeps
// the previous snapshot and the dirty indication, and stops instead of
// looping, so the next event or 5-minute tick retries without spinning.
func (s *Server) refreshProjectsIndex(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	if !s.hasStoredHistory() && s.projects.fetch == nil {
		return nil
	}

	st := &s.projects
	st.mu.Lock()
	st.dirty = true
	if !st.running {
		st.running = true
		st.done = make(chan struct{})
		go s.runProjectsRefresh(st.done)
	}
	done := st.done
	st.mu.Unlock()
	select {
	case <-done:
	case <-ctx.Done():
		return ctx.Err()
	}
	st.mu.RLock()
	defer st.mu.RUnlock()
	return st.err
}

// Shared scans belong to the server, while every caller waits independently.
func (s *Server) runProjectsRefresh(done chan struct{}) {
	// Plugin cleanup must not erase the lifetime of queued shared work.
	ctx, cancel := context.WithTimeout(s.lifetime(), time.Minute)
	defer cancel()
	module.RunWithRecover("projects-index", func() {
		if err := s.driveProjectsRefresh(ctx, done); err != nil {
			log.WithError(err).Warn("refreshing projects index")
		}
	})
}

// driveProjectsRefresh runs refresh iterations until one completes with
// no newer request pending, then settles the cycle and releases every
// joined caller. See refreshProjectsIndex for the state machine.
func (s *Server) driveProjectsRefresh(ctx context.Context, done chan struct{}) error {
	st := &s.projects
	settled := false
	defer func() {
		if settled {
			return
		}
		// Panic path: never leave running=true, which would wedge
		// every future refresh (and its waiters) permanently.
		st.mu.Lock()
		st.dirty = true
		st.err = errProjectsRefreshAborted
		st.running = false
		close(done)
		st.mu.Unlock()
	}()

	for {
		st.mu.Lock()
		st.dirty = false
		st.startedAt = time.Now()
		st.mu.Unlock()

		err := s.refreshProjectsIndexOnce(ctx)

		// The dirty check and the settle must share one lock hold:
		// otherwise a request slipping in between would join a cycle
		// that is already finishing and lose its follow-up.
		st.mu.Lock()
		if err == nil && st.dirty {
			st.mu.Unlock()
			continue
		}
		if err != nil {
			st.dirty = true
		}
		st.err = err
		st.running = false
		settled = true
		close(done)
		st.mu.Unlock()
		return err
	}
}

// refreshProjectsForHistory brings the snapshot up to a newer history version.
// Every commit moves that version and every changed snapshot makes the browser
// read again, so an immediate refresh per read would recount without pause
// while an agent works. A new project still refreshes at once; anything else
// waits until historyInterval after the previous refresh began.
// The reader never waits, neither for a refresh nor for the check.
func (s *Server) refreshProjectsForHistory(version int64) {
	st := &s.projects
	st.mu.Lock()
	defer st.mu.Unlock()
	st.wantVersion = max(st.wantVersion, version)
	s.refreshProjectsWhenDueLocked()
	throttled := st.trailing != nil && st.directories != nil && s.lifetime().Err() == nil
	if throttled && st.wantVersion > st.checkedVersion && !st.checking {
		st.checking = true
		st.checks.Go(func() { module.RunWithRecover("projects-index", s.checkNewProjects) })
	}
}

// joinProjectChecks waits for a running check. Call it after the lifetime is
// canceled: a check registers under projects.mu only while the lifetime is live,
// so once the lock has been taken here, no other one can start.
func (s *Server) joinProjectChecks() {
	s.projects.mu.Lock()
	s.projects.mu.Unlock() //nolint:staticcheck // Only orders registration before the wait.
	s.projects.checks.Wait()
}

// checkNewProjects refreshes at once when commits that were not checked before
// are in a directory the snapshot does not have. It repeats for versions that
// readers ask for meanwhile, and for a snapshot published meanwhile, about
// which the result says nothing. A failed check is left to the next read.
func (s *Server) checkNewProjects() {
	ctx, cancel := s.lifetimeCall()
	defer cancel()
	st := &s.projects
	lookup := st.lookup
	if lookup == nil {
		lookup = func(ctx context.Context, since int64) ([]string, error) {
			return s.historyAnalytics.Store.ChangedDirectories(ctx, s.historyOwner, since)
		}
	}
	st.mu.Lock()
	defer func() {
		st.checking = false
		st.mu.Unlock()
	}()
	for st.wantVersion > st.checkedVersion {
		version, since, snapshot := st.wantVersion, st.checkedVersion, st.refreshedAt
		changed, err := func() ([]string, error) {
			st.mu.Unlock()
			defer st.mu.Lock() // Also after a panic, for the deferred unlock.
			return lookup(ctx, since)
		}()
		if err != nil {
			if ctx.Err() == nil {
				log.WithError(err).Warn("looking for new projects")
			}
			break
		}
		if !st.refreshedAt.Equal(snapshot) {
			continue
		}
		st.checkedVersion = version
		if slices.ContainsFunc(changed, func(dir string) bool { _, ok := st.directories[dir]; return !ok }) {
			s.triggerProjectsIndexRefreshLocked()
			break // It covers every version asked for until now.
		}
	}
}

// refreshProjectsWhenDueLocked refreshes for wantVersion, or arms the trailing
// timer when the interval has not passed. The caller holds projects.mu.
func (s *Server) refreshProjectsWhenDueLocked() {
	st := &s.projects
	if st.trailing != nil || st.wantVersion <= st.historyVersion {
		return
	}
	interval := st.historyInterval
	if interval == 0 {
		interval = projectsHistoryInterval
	}
	wait := interval - time.Since(st.startedAt)
	if wait <= 0 {
		if !st.running {
			s.triggerProjectsIndexRefreshLocked()
			return
		}
		wait = interval // The running refresh may already cover wantVersion.
	}
	st.trailing = time.AfterFunc(wait, func() {
		st.mu.Lock()
		defer st.mu.Unlock()
		st.trailing = nil
		// Shutdown cancels the lifetime before it looks for a running refresh.
		if s.lifetime().Err() == nil {
			s.refreshProjectsWhenDueLocked()
		}
	})
}

func (s *Server) refreshProjectsIndexOnce(ctx context.Context) error {
	ctx, span := telemetry.Tracer().Start(ctx, "ocman.projects_index.refresh")
	defer span.End()

	start := time.Now()
	version, err := s.projectHistoryVersion(ctx)
	if err != nil {
		return err
	}
	projects, err := s.getProjects(ctx)
	directories := make(map[string]struct{}, len(projects))
	for _, p := range projects {
		directories[p.Directory] = struct{}{}
	}
	if err == nil {
		projects, err = s.pluginsModule().AssociateProjects(ctx, projects)
	}
	if err == nil {
		s.markPrivateProjects(projects)
		enrich := s.projects.enrich
		if enrich == nil {
			enrich = remote.EnrichProjectStats
		}
		err = enrich(ctx, projects)
	}
	dur := time.Since(start)
	if projectsIndexRefreshDuration != nil {
		projectsIndexRefreshDuration.Record(ctx, float64(dur.Microseconds())/1000.0)
	}
	if err != nil {
		span.RecordError(err)
		if projectsIndexRefreshErrors != nil {
			projectsIndexRefreshErrors.Add(ctx, 1)
		}
		return err
	}

	refreshedAt := time.Now()
	s.projects.mu.Lock()
	changed := !s.projects.loaded || !reflect.DeepEqual(s.projects.data, projects)
	s.projects.data = cloneProjectStats(projects)
	s.projects.loaded = true
	s.projects.refreshedAt = refreshedAt
	s.projects.historyVersion = version
	s.projects.directories = directories
	s.projects.checkedVersion = version
	s.projects.mu.Unlock()

	s.persistProjectsIndex(ctx, projects, refreshedAt)
	if changed {
		s.broadcastGlobalEvent("ocman.projects.changed", []byte(`{}`))
	}

	return nil
}

// Only the owner knows its plugin root. Keep private rows in the inventory
// because a hub may have saved merges for them, even after the source is gone.
func (s *Server) markPrivateProjects(projects []db.ProjectStats) {
	if s.stateDB == nil {
		return
	}
	root := s.stateDB.PluginDataRoot()
	if root == "" {
		return
	}
	for i := range projects {
		rel, err := filepath.Rel(root, projects[i].Directory)
		projects[i].PrivatePlugin = err == nil && filepath.IsLocal(rel)
	}
}

func (s *Server) loadProjectsIndexCache(ctx context.Context) {
	if s.historyAnalytics == nil || s.historyAnalytics.Store == nil {
		return
	}
	data, refreshedAt, err := s.historyAnalytics.Store.ProjectsCache(ctx, s.historyOwner)
	if err != nil {
		log.WithError(err).Warn("loading projects cache")
		return
	}
	if data == nil {
		return
	}
	var projects []db.ProjectStats
	if err := json.Unmarshal(data, &projects); err != nil {
		log.WithError(err).Warn("decoding projects cache")
		return
	}
	s.markPrivateProjects(projects)
	s.projects.mu.Lock()
	s.projects.data = projects
	s.projects.loaded = true
	s.projects.dirty = true
	s.projects.refreshedAt = refreshedAt
	s.projects.mu.Unlock()
}

func (s *Server) persistProjectsIndex(ctx context.Context, projects []db.ProjectStats, refreshedAt time.Time) {
	if s.historyAnalytics == nil || s.historyAnalytics.Store == nil {
		return
	}
	data, err := json.Marshal(projects)
	if err == nil {
		err = s.historyAnalytics.Store.SaveProjectsCache(ctx, s.historyOwner, data, refreshedAt)
	}
	if err != nil {
		log.WithError(err).Warn("saving projects cache")
	}
}

func (s *Server) getProjects(ctx context.Context) ([]db.ProjectStats, error) {
	if fetch := s.projects.fetch; fetch != nil {
		return fetch()
	}
	return s.storedProjects(ctx)
}

func (s *Server) projectsSnapshot() ([]db.ProjectStats, bool) {
	projects, loaded, _ := s.projectsSnapshotState()
	return projects, loaded
}

func (s *Server) projectsSnapshotState() ([]db.ProjectStats, bool, bool) {
	s.projects.mu.RLock()
	defer s.projects.mu.RUnlock()
	return cloneProjectStats(s.projects.data), s.projects.loaded, s.projects.dirty
}

func cloneProjectStats(projects []db.ProjectStats) []db.ProjectStats {
	if len(projects) == 0 {
		return nil
	}
	cloned := make([]db.ProjectStats, len(projects))
	copy(cloned, projects)
	for i := range cloned {
		cloned[i].UpstreamKeys = slices.Clone(projects[i].UpstreamKeys)
		cloned[i].ForgeRemotes = slices.Clone(projects[i].ForgeRemotes)
	}
	return cloned
}
