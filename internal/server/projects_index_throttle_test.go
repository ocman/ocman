package server

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/statev2"
)

// throttledProjects is a server on a real history store. It counts refreshes
// through enrich, which runs once in each of them.
func throttledProjects(t *testing.T) (srv *Server, commit func(id, dir string), refreshes *atomic.Int64) {
	t.Helper()
	srv, _ = newSessionsTestServer(t)
	history := storedProjectFixture(t, srv)
	refreshes = &atomic.Int64{}
	srv.projects.enrich = func(context.Context, []db.ProjectStats) error {
		refreshes.Add(1)
		return nil
	}
	commit = func(id, dir string) {
		t.Helper()
		if _, err := history.Commit(t.Context(), statev2.Batch{Session: statev2.Session{Key: statev2.Key{InstanceID: "fixture", SessionID: id}, Directory: dir}}); err != nil {
			t.Fatal(err)
		}
	}
	return srv, commit, refreshes
}

func readHostProjects(t *testing.T, srv *Server) []db.ProjectStats {
	t.Helper()
	rows, err := srv.hostProjects(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return rows
}

// While an agent works, every commit moves the history version and every
// changed refresh makes the browser read the list again. Those reads must not
// turn each commit into another full recount.
func TestProjectsRefreshIsBoundedDuringContinuousCommits(t *testing.T) {
	srv, commit, refreshes := throttledProjects(t)
	commit("first", "/repo")
	readHostProjects(t, srv)
	const commits = 20
	for i := range commits {
		commit(fmt.Sprint("session-", i), "/repo")
		readHostProjects(t, srv)
		waitProjectsIdle(t, srv)
	}
	if got := refreshes.Load(); got > 2 {
		t.Fatalf("%d commits caused %d refreshes, want at most 2", commits, got)
	}
}

// The last commits of a burst must reach the list without another request.
func TestProjectsTrailingRefreshPublishesTheLastCommit(t *testing.T) {
	srv, commit, refreshes := throttledProjects(t)
	srv.projects.historyInterval = 300 * time.Millisecond
	sub, unsubscribe := srv.broadcastHub.subscribe()
	defer unsubscribe()
	commit("first", "/repo")
	readHostProjects(t, srv)
	if !projectsChanged(sub, 5*time.Second) {
		t.Fatal("first load was not announced")
	}
	commit("second", "/repo")
	commit("third", "/repo")
	if rows := readHostProjects(t, srv); rows[0].SessionCount != 1 {
		t.Fatalf("read did not return the previous snapshot: %+v", rows)
	}
	if !projectsChanged(sub, 5*time.Second) {
		t.Fatal("trailing refresh did not run")
	}
	if rows := readHostProjects(t, srv); rows[0].SessionCount != 3 {
		t.Fatalf("settled projects = %+v", rows)
	}
	// Once settled, neither the timer nor further reads refresh again.
	time.Sleep(400 * time.Millisecond)
	readHostProjects(t, srv)
	waitProjectsIdle(t, srv)
	if got := refreshes.Load(); got != 2 {
		t.Fatalf("refreshes = %d, want 2", got)
	}
}

func TestProjectsIntervalDoesNotDelayNewProjectsOrExplicitRefreshes(t *testing.T) {
	srv, commit, refreshes := throttledProjects(t)
	srv.projects.historyInterval = time.Hour
	commit("first", "/repo")
	readHostProjects(t, srv)
	commit("second", "/repo")
	readHostProjects(t, srv) // Arms the trailing timer.
	commit("new", "/new")
	readHostProjects(t, srv)
	waitProjectsIdle(t, srv)
	if rows := readHostProjects(t, srv); len(rows) != 2 {
		t.Fatalf("new project waited for the interval: %+v", rows)
	}
	commit("fourth", "/new")
	if err := srv.refreshProjectsIndex(t.Context()); err != nil {
		t.Fatal(err)
	}
	total := 0
	for _, p := range readHostProjects(t, srv) {
		total += p.SessionCount
	}
	if total != 4 {
		t.Fatalf("explicit refresh returned %d sessions, want 4", total)
	}
	if got := refreshes.Load(); got != 3 {
		t.Fatalf("refreshes = %d, want 3", got)
	}
}

// A refresh that outlives the interval must not be followed straight away by
// another one for history it may already cover.
func TestProjectsTrailingRefreshWaitsForARunningOne(t *testing.T) {
	srv, commit, refreshes := throttledProjects(t)
	srv.projects.historyInterval = 20 * time.Millisecond
	commit("first", "/repo")
	readHostProjects(t, srv)
	entered, release := make(chan struct{}), make(chan struct{})
	srv.projects.mu.Lock()
	srv.projects.enrich = func(context.Context, []db.ProjectStats) error {
		if refreshes.Add(1) == 2 {
			close(entered)
			<-release
		}
		return nil
	}
	srv.projects.mu.Unlock()
	commit("second", "/repo")
	go func() { _ = srv.refreshProjectsIndex(context.Background()) }()
	<-entered
	time.Sleep(50 * time.Millisecond)
	readHostProjects(t, srv)
	srv.projects.mu.RLock()
	dirty, armed := srv.projects.dirty, srv.projects.trailing != nil
	srv.projects.mu.RUnlock()
	close(release)
	if dirty || !armed {
		t.Fatalf("running refresh got a follow-up (dirty=%v) instead of a timer (armed=%v)", dirty, armed)
	}
	waitProjectsIdle(t, srv)
	time.Sleep(60 * time.Millisecond)
	waitProjectsIdle(t, srv)
	if got := refreshes.Load(); got != 2 {
		t.Fatalf("refreshes = %d, want 2", got)
	}
}

func TestProjectsTrailingRefreshStopsWithTheServer(t *testing.T) {
	srv, commit, refreshes := throttledProjects(t)
	srv.projects.historyInterval = time.Hour
	commit("first", "/repo")
	readHostProjects(t, srv)
	commit("second", "/repo")
	readHostProjects(t, srv)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	srv.lifetimeMu.Lock()
	srv.lifetimeCtx = ctx
	srv.lifetimeMu.Unlock()
	// Let the armed timer fire now, with the interval over.
	srv.projects.mu.Lock()
	srv.projects.startedAt = time.Time{}
	srv.projects.trailing.Reset(0)
	srv.projects.mu.Unlock()
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(time.Millisecond) {
		srv.projects.mu.RLock()
		fired, running := srv.projects.trailing == nil, srv.projects.running
		srv.projects.mu.RUnlock()
		if running {
			t.Fatal("trailing refresh started after shutdown")
		}
		if fired {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("trailing timer did not fire")
		}
	}
	if got := refreshes.Load(); got != 1 {
		t.Fatalf("refreshes after shutdown = %d, want 1", got)
	}
}

// Reads during the interval look for new projects only in commits that no
// earlier read has looked at.
func TestProjectsDirectoryLookupRunsOncePerVersion(t *testing.T) {
	srv, commit, refreshes := throttledProjects(t)
	srv.projects.historyInterval = time.Hour
	commit("first", "/repo")
	readHostProjects(t, srv)
	commit("second", "/repo")
	readHostProjects(t, srv)
	srv.projects.checks.Wait()
	// Any lookup over the commits already checked would now find a new project.
	srv.projects.mu.Lock()
	srv.projects.directories = map[string]struct{}{"/later": {}}
	srv.projects.mu.Unlock()
	readHostProjects(t, srv)
	waitProjectsIdle(t, srv)
	commit("third", "/later")
	readHostProjects(t, srv)
	waitProjectsIdle(t, srv)
	if got := refreshes.Load(); got != 1 {
		t.Fatalf("refreshes = %d, want 1: checked commits were read again", got)
	}
}

// Reads return the known list while another read's lookup is still running.
// They share that lookup, and a version it did not cover is looked up after it.
func TestProjectsConcurrentReadsShareDirectoryLookup(t *testing.T) {
	srv, commit, refreshes := throttledProjects(t)
	srv.projects.historyInterval = time.Hour
	commit("first", "/repo")
	readHostProjects(t, srv)
	entered, release := make(chan struct{}, 10), make(chan struct{})
	var lookups atomic.Int64
	srv.projects.lookup = func(ctx context.Context, since int64) ([]string, error) {
		lookups.Add(1)
		changed, err := srv.historyAnalytics.Store.ChangedDirectories(ctx, srv.historyOwner, since)
		entered <- struct{}{}
		select {
		case <-release:
			return changed, err
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	read := func() {
		t.Helper()
		done := make(chan error, 1)
		go func() { _, err := srv.hostProjects(t.Context()); done <- err }()
		select {
		case err := <-done:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(5 * time.Second):
			t.Error("read waited for a directory lookup")
		}
	}
	commit("second", "/repo")
	read()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("directory lookup did not start")
	}
	read()
	commit("new", "/new")
	read()
	read()
	if got := lookups.Load(); got != 1 {
		t.Errorf("lookups while one was running = %d, want 1", got)
	}
	close(release)
	waitProjectsIdle(t, srv)
	if got := lookups.Load(); got != 2 {
		t.Errorf("lookups = %d, want 2: one per history version", got)
	}
	if rows := readHostProjects(t, srv); len(rows) != 2 || refreshes.Load() != 2 {
		t.Errorf("new project waited for the interval: %+v after %d refreshes", rows, refreshes.Load())
	}
}

// A remote read can outlive the start of shutdown, which joins the lookups.
func TestProjectsDirectoryLookupDoesNotStartDuringShutdown(t *testing.T) {
	srv, commit, _ := throttledProjects(t)
	srv.projects.historyInterval = time.Hour
	commit("first", "/repo")
	readHostProjects(t, srv)
	var lookups atomic.Int64
	srv.projects.lookup = func(context.Context, int64) ([]string, error) { lookups.Add(1); return nil, nil }
	commit("second", "/repo")
	ctx, cancel := context.WithCancel(t.Context())
	srv.lifetimeMu.Lock()
	srv.lifetimeCtx = ctx
	srv.lifetimeMu.Unlock()
	cancel()
	var reads sync.WaitGroup
	for range 20 {
		reads.Go(func() { srv.refreshProjectsForHistory(2) })
		srv.joinProjectChecks()
	}
	reads.Wait()
	srv.projects.checks.Wait()
	if got := lookups.Load(); got != 0 {
		t.Fatalf("%d lookups started during shutdown", got)
	}
}

func TestProjectsDirectoryLookupSurvivesPanic(t *testing.T) {
	srv, commit, _ := throttledProjects(t)
	srv.projects.historyInterval = time.Hour
	commit("first", "/repo")
	readHostProjects(t, srv)
	srv.projects.lookup = func(context.Context, int64) ([]string, error) { panic("lookup") }
	commit("new", "/new")
	readHostProjects(t, srv)
	srv.projects.checks.Wait()
	srv.projects.lookup = nil
	readHostProjects(t, srv)
	waitProjectsIdle(t, srv)
	if rows := readHostProjects(t, srv); len(rows) != 2 {
		t.Fatalf("a panic stopped later lookups: %+v", rows)
	}
}

// A project that is known to the old snapshot but not to the one replacing it
// is new again, even when a read looked at its commit in between.
func TestProjectsDirectoryLookupIsRepeatedForANewSnapshot(t *testing.T) {
	srv, commit, refreshes := throttledProjects(t)
	srv.projects.historyInterval = time.Hour
	commit("first", "/repo")
	commit("old", "/back")
	readHostProjects(t, srv)
	if _, err := srv.historyAnalytics.Store.Commit(t.Context(), statev2.Batch{ExpectedRevision: 1, Session: statev2.Session{
		Key: statev2.Key{InstanceID: "fixture", SessionID: "old"}, Directory: "/back", SourceDeleted: true}}); err != nil {
		t.Fatal(err)
	}
	entered, release := make(chan struct{}), make(chan struct{})
	srv.projects.mu.Lock()
	srv.projects.enrich = func(context.Context, []db.ProjectStats) error {
		if refreshes.Add(1) == 2 {
			close(entered)
			<-release
		}
		return nil
	}
	srv.projects.mu.Unlock()
	srv.triggerProjectsIndexRefresh()
	<-entered // The refresh has read the projects, without /back.
	commit("new", "/back")
	readHostProjects(t, srv)
	srv.projects.checks.Wait()
	close(release)
	waitProjectsIdle(t, srv)
	readHostProjects(t, srv)
	waitProjectsIdle(t, srv)
	if rows := readHostProjects(t, srv); len(rows) != 2 {
		t.Fatalf("re-added project waited for the interval: %+v", rows)
	}
}

func TestProjectsRefreshWhenChangedDirectoriesFail(t *testing.T) {
	srv, commit, _ := throttledProjects(t)
	commit("first", "/repo")
	readHostProjects(t, srv)
	_ = srv.historyAnalytics.Store.Close()
	srv.refreshProjectsForHistory(99)
	srv.projects.checks.Wait()
	srv.projects.mu.RLock()
	defer srv.projects.mu.RUnlock()
	if srv.projects.trailing == nil {
		t.Fatal("failed lookup dropped the trailing refresh")
	}
	if srv.projects.checkedVersion >= 99 {
		t.Fatal("failed lookup will not be retried")
	}
}

func waitProjectsIdle(t *testing.T, srv *Server) {
	t.Helper()
	srv.projects.checks.Wait()
	srv.projects.mu.RLock()
	done, running := srv.projects.done, srv.projects.running
	srv.projects.mu.RUnlock()
	if running {
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("projects refresh did not finish")
		}
	}
}

// The browser reads the list again on every ocman.projects.changed. With
// commits arriving in between, one read used to keep refreshes going with no
// other request.
func TestProjectsChangedEventDoesNotFeedItself(t *testing.T) {
	srv, commit, refreshes := throttledProjects(t)
	sub, unsubscribe := srv.broadcastHub.subscribe()
	defer unsubscribe()
	commit("first", "/repo")
	readHostProjects(t, srv)
	for i := range 20 {
		if !projectsChanged(sub, 250*time.Millisecond) {
			return // The loop ended by itself.
		}
		commit(fmt.Sprint("session-", i), "/repo")
		readHostProjects(t, srv)
	}
	t.Fatalf("projects.changed fed itself through %d refreshes", refreshes.Load())
}

func projectsChanged(sub *broadcastSub, wait time.Duration) bool {
	timeout := time.After(wait)
	for {
		select {
		case event := <-sub.ch:
			if event.event == "ocman.projects.changed" {
				return true
			}
		case <-timeout:
			return false
		}
	}
}
