package server

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/state"
)

func TestProjectsSharedRefreshSurvivesInitiatorCancellation(t *testing.T) {
	srv := New(nil, nil, "", nil, nil)
	entered, release := make(chan struct{}, 1), make(chan struct{})
	var released sync.Once
	srv.projects.fetch = func() ([]db.ProjectStats, error) { return []db.ProjectStats{{Directory: "/repo"}}, nil }
	srv.projects.enrich = func(ctx context.Context, _ []db.ProjectStats) error {
		select {
		case entered <- struct{}{}:
		default:
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-release:
			return nil
		}
	}
	firstCtx, cancelFirst := context.WithCancel(t.Context())
	first, second := make(chan error, 1), make(chan error, 1)
	t.Cleanup(func() { cancelFirst(); released.Do(func() { close(release) }); <-first; <-second })
	go func() { first <- srv.refreshProjectsIndex(firstCtx); close(first) }()
	<-entered
	go func() { second <- srv.refreshProjectsIndex(t.Context()); close(second) }()
	waitProjectsDirty(t, srv)
	cancelFirst()
	if err := <-first; !errors.Is(err, context.Canceled) {
		t.Fatalf("initiator error=%v", err)
	}
	released.Do(func() { close(release) })
	if err := <-second; err != nil {
		t.Fatalf("another client's cancellation poisoned shared work: %v", err)
	}
}

func TestProjectsRefreshWaiterCanCancel(t *testing.T) {
	srv := New(nil, nil, "", nil, nil)
	started, release := make(chan struct{}), make(chan struct{})
	var once atomic.Bool
	srv.projects.fetch = func() ([]db.ProjectStats, error) {
		if !once.Swap(true) {
			close(started)
		}
		<-release
		return nil, nil
	}
	driverDone := make(chan error, 1)
	go func() { driverDone <- srv.refreshProjectsIndex(t.Context()) }()
	t.Cleanup(func() { close(release); <-driverDone })
	<-started
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	waiterDone := make(chan error, 1)
	go func() { waiterDone <- srv.refreshProjectsIndex(ctx) }()
	select {
	case err := <-waiterDone:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("waiter error=%v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("canceled waiter blocked on the active refresh")
	}
}

// TestRefreshProjectsIndex_SetsLoadedFlag asserts that after a successful
// refresh the loaded flag is true and projectsSnapshot reports loaded.
func TestRefreshProjectsIndex_SetsLoadedFlag(t *testing.T) {
	srv := testServer(t)

	_, loaded := srv.projectsSnapshot()
	if loaded {
		t.Fatal("expected loaded=false before first refresh")
	}

	if err := srv.refreshProjectsIndex(t.Context()); err != nil {
		t.Fatalf("refreshProjectsIndex: %v", err)
	}

	_, loaded = srv.projectsSnapshot()
	if !loaded {
		t.Error("expected loaded=true after successful refresh")
	}
}

func TestProjectsIndexHidesUnassociatedPluginWorkspaces(t *testing.T) {
	srv, _, _ := identityHTTPFixture(t)
	root := srv.stateDB.PluginDataRoot()
	workspace := filepath.Join(root, "reader", "model-workspaces", "hash")
	merged := filepath.Join(workspace, "merged")
	target := state.ProjectMergeTarget{Key: state.ProjectMergeKey("", "/repo"), Directory: "/repo"}
	if err := srv.stateDB.MergeProjects(t.Context(), []string{state.ProjectMergeKey("", merged)}, target); err != nil {
		t.Fatal(err)
	}
	rows := func() []db.ProjectStats {
		return []db.ProjectStats{
			{Directory: workspace}, {Directory: filepath.Join(workspace, "deleted-source")},
			{Directory: root + "-other/model-workspaces"},
			{Directory: filepath.Join(workspace, "linked"), AssociatedDirectory: "/repo", SessionCount: 2},
			{Directory: merged, SessionCount: 3, TotalCost: 9},
			{Directory: "/repo", SessionCount: 1, LastUsed: 1},
		}
	}
	check := func(stage string) {
		got := getProjects(t, srv)
		if len(got) != 2 || got[0].Directory != "/repo" || got[0].SessionCount != 6 || got[0].TotalCost != 9 || got[1].Directory != root+"-other/model-workspaces" {
			t.Errorf("%s projects: %+v", stage, got)
		}
		rr := httptest.NewRecorder()
		body := `{"checkouts":[{"directory":"` + merged + `"}]}`
		serveModule(srv, srv.projectsModule(), rr, httptest.NewRequest(http.MethodPost, "/api/projects/resolve", strings.NewReader(body)))
		if rr.Code != 200 || !strings.Contains(rr.Body.String(), `"directory":"/repo"`) {
			t.Errorf("%s resolution: %s", stage, rr.Body)
		}
	}
	srv.persistProjectsIndex(t.Context(), rows(), time.Now())
	srv.loadProjectsIndexCache(t.Context())
	srv.projects.dirty = false // Read the upgrade cache without scheduling a refresh.
	srv.projects.fetch = func() ([]db.ProjectStats, error) { return rows(), nil }
	srv.projects.enrich = func(context.Context, []db.ProjectStats) error { return nil }
	check("cached")
	if err := srv.refreshProjectsIndex(t.Context()); err != nil {
		t.Fatal(err)
	}
	check("refreshed")
}

func TestProjectsIndexUnchangedPrivateInventory(t *testing.T) {
	srv, _, _ := identityHTTPFixture(t)
	srv.projects.fetch = func() ([]db.ProjectStats, error) {
		return []db.ProjectStats{{Directory: filepath.Join(srv.stateDB.PluginDataRoot(), "reader")}}, nil
	}
	srv.projects.enrich = func(context.Context, []db.ProjectStats) error { return nil }
	if err := srv.refreshProjectsIndex(t.Context()); err != nil {
		t.Fatal(err)
	}
	sub, unsubscribe := srv.broadcastHub.subscribe()
	defer unsubscribe()
	if err := srv.refreshProjectsIndex(t.Context()); err != nil {
		t.Fatal(err)
	}
	select {
	case event := <-sub.ch:
		t.Errorf("unexpected unchanged event: %q", event.event)
	default:
	}
}

func TestRefreshProjectsIndexPersistsCache(t *testing.T) {
	srv := testServer(t)
	srv.projects.fetch = func() ([]db.ProjectStats, error) {
		return []db.ProjectStats{{Directory: "/fresh", SessionCount: 2}}, nil
	}
	if err := srv.refreshProjectsIndex(t.Context()); err != nil {
		t.Fatal(err)
	}

	srv.projects = projectsIndexState{}
	srv.loadProjectsIndexCache(t.Context())
	projects, loaded := srv.projectsSnapshot()
	if !loaded || len(projects) != 1 || projects[0].Directory != "/fresh" || projects[0].SessionCount != 2 {
		t.Fatalf("loaded=%v projects=%#v", loaded, projects)
	}
}

func TestRefreshProjectsIndexBroadcastsOnlyChanges(t *testing.T) {
	srv := New(nil, nil, "", nil, nil)
	srv.projects.fetch = func() ([]db.ProjectStats, error) {
		return []db.ProjectStats{{Directory: "/repo"}}, nil
	}
	sub, unsubscribe := srv.broadcastHub.subscribe()
	defer unsubscribe()

	if err := srv.refreshProjectsIndex(t.Context()); err != nil {
		t.Fatal(err)
	}
	select {
	case event := <-sub.ch:
		if event.event != "ocman.projects.changed" {
			t.Fatalf("event = %q", event.event)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for projects changed event")
	}

	if err := srv.refreshProjectsIndex(t.Context()); err != nil {
		t.Fatal(err)
	}
	select {
	case event := <-sub.ch:
		t.Fatalf("unexpected unchanged event: %q", event.event)
	default:
	}
}

// TestRefreshProjectsIndex_NilDB is a no-op guard: when the server has
// no database, refreshProjectsIndex must return nil without panicking.
func TestRefreshProjectsIndex_NilDB(t *testing.T) {
	srv := &Server{}
	if err := srv.refreshProjectsIndex(t.Context()); err != nil {
		t.Errorf("expected nil error with nil db, got %v", err)
	}
}

// TestProjectsSnapshot_ReturnsClone verifies that mutations to the returned
// slice do not corrupt the index's internal state (defensive copy contract).
func TestProjectsSnapshot_ReturnsClone(t *testing.T) {
	srv := testServer(t)

	srv.projects.mu.Lock()
	srv.projects.data = []db.ProjectStats{
		{Directory: "/repo/a"},
		{Directory: "/repo/b"},
	}
	srv.projects.loaded = true
	srv.projects.mu.Unlock()

	snap1, _ := srv.projectsSnapshot()
	if len(snap1) != 2 {
		t.Fatalf("want 2 entries, got %d", len(snap1))
	}

	// Mutate the returned slice; the internal state must be unchanged.
	snap1[0].Directory = "/mutated"

	snap2, _ := srv.projectsSnapshot()
	if snap2[0].Directory == "/mutated" {
		t.Error("projectsSnapshot must return an independent copy, not a reference to internal state")
	}
}

// TestCloneProjectStats_EmptyReturnsNil ensures the helper returns nil
// (not an empty slice) for empty input, matching the DB convention.
func TestCloneProjectStats_EmptyReturnsNil(t *testing.T) {
	if got := cloneProjectStats(nil); got != nil {
		t.Errorf("cloneProjectStats(nil) = %v, want nil", got)
	}
	if got := cloneProjectStats([]db.ProjectStats{}); got != nil {
		t.Errorf("cloneProjectStats([]) = %v, want nil", got)
	}
}

// TestCloneProjectStats_CopiesEntries verifies values are preserved and
// the clone is independent from the source.
func TestCloneProjectStats_CopiesEntries(t *testing.T) {
	src := []db.ProjectStats{{Directory: "/a"}, {Directory: "/b"}}
	dst := cloneProjectStats(src)
	if len(dst) != 2 || dst[0].Directory != "/a" || dst[1].Directory != "/b" {
		t.Errorf("unexpected clone result: %+v", dst)
	}
	src[0].Directory = "/changed"
	if dst[0].Directory != "/a" {
		t.Error("clone shares memory with source")
	}
}
