package owned

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/sessioncatalog"
	"github.com/ocman/ocman/internal/state/statetest"
	"github.com/ocman/ocman/internal/statev2"
	"github.com/ocman/ocman/internal/statev2/statev2test"
	"github.com/ocman/ocman/internal/testutil"
)

type backgroundReaderContext struct {
	context.Context
	entered chan struct{}
	once    sync.Once
}

func (c *backgroundReaderContext) Err() error {
	err := c.Context.Err()
	c.once.Do(func() { close(c.entered) })
	return err
}

func TestBackgroundReaderCancelsWhileRefreshIsBlocked(t *testing.T) {
	ctx := t.Context()
	core := statetest.Open(t, sessioncatalog.Schema)
	store, err := sessioncatalog.New(core)
	if err != nil {
		t.Fatal(err)
	}
	a, err := New(ctx, &nativePlatform{id: "test", source: "source"}, store, statev2test.Open(t), "owner")
	if err != nil {
		t.Fatal(err)
	}
	// Hold every read connection so the refresh has to wait for one.
	pool := core.ReadOnlySQL()
	var workers sync.WaitGroup
	defer workers.Wait()
	for range pool.Stats().MaxOpenConnections {
		conn, err := pool.Conn(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
	}
	poolWaits := pool.Stats().WaitCount
	workers.Go(func() {
		if _, err := a.backgroundSnapshot(ctx); err != nil {
			t.Error(err)
		}
	})
	testutil.WaitFor(t, 5*time.Second, "refresh waiting for a catalogue read connection", func() bool {
		return pool.Stats().WaitCount > poolWaits
	})

	reader, cancel := context.WithCancel(ctx)
	defer cancel()
	started := &backgroundReaderContext{Context: reader, entered: make(chan struct{})}
	result := make(chan error, 1)
	workers.Go(func() {
		_, err := a.backgroundSnapshot(started)
		result <- err
	})
	select {
	case <-started.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("reader did not reach the refresh gate")
	}
	cancel()
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("queued reader returned %v, want context.Canceled", err)
		}
	case <-time.After(time.Second):
		t.Fatal("canceled reader still waiting for the refresh")
	}
}

func TestSidebarAndConversationShareBackgroundDerivation(t *testing.T) {
	statements := trackSidebarStatements(t)
	a, p, id := storedFixture(t)
	a.native = &sidebarNative{nativePlatform: p, t: t}
	w := &sidebarWorker{adapter: a}
	ctx := t.Context()
	if err := w.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer w.Close(ctx)
	event := benchmarkBackgroundEvent("native", 1)
	a.observeBackground(event, "")
	read := func(tasks, services int) {
		t.Helper()
		session, err := a.Session(ctx, id, 10, 0)
		if err != nil || session.Session.BackgroundTaskCount != tasks || session.Session.BackgroundServiceCount != services {
			t.Fatalf("conversation counts want %d/%d: %+v %v", tasks, services, session, err)
		}
		if err := w.snapshot(ctx); err != nil {
			t.Fatal(err)
		}
		r, err := a.SidebarSession(ctx, id)
		if err != nil || r.BackgroundTaskCount != tasks || r.BackgroundServiceCount != services {
			t.Fatalf("sidebar counts want %d/%d: %+v %v", tasks, services, r, err)
		}
	}
	queries := statements.overrides.Load()
	read(1, 0)
	for range 3 {
		a.observeBackground(event, "")
		read(1, 0)
	}
	if n := statements.overrides.Load() - queries; n != 1 {
		t.Fatalf("initial and unchanged reads ran %d override queries, want 1", n)
	}
	queries = statements.overrides.Load()
	if err := a.SetBackgroundLifecycle(ctx, platforms.SetBackgroundLifecycleRequest{SessionID: id, TaskID: "shell", Lifecycle: "service"}); err != nil {
		t.Fatal(err)
	}
	read(1, 1)
	if n := statements.overrides.Load() - queries; n != 1 {
		t.Fatalf("override mutation ran %d override queries, want 1", n)
	}
	first, err := a.BackgroundTasks(ctx, id)
	if err != nil || len(first.Tasks) != 1 {
		t.Fatalf("task details: %+v %v", first, err)
	}
	first.Tasks[0].Lifecycle = "task"
	second, err := a.BackgroundTasks(ctx, id)
	if err != nil || second.Tasks[0].Lifecycle != "service" {
		t.Fatalf("caller mutated shared task details: %+v %v", second, err)
	}
	a.observeBackground([]byte(`{"backgroundTasks":{}}`), "server.connected")
	read(0, 0)
	if n := statements.overrides.Load() - queries; n != 1 {
		t.Fatalf("reconnect reread overrides: %d queries since the mutation", n)
	}
}

func TestBackgroundOverridesInvalidateAcrossStoreHandlesWithoutCrossingScope(t *testing.T) {
	ctx := t.Context()
	core := statetest.Open(t, sessioncatalog.Schema)
	store, err := sessioncatalog.New(core)
	if err != nil {
		t.Fatal(err)
	}
	writer, err := sessioncatalog.New(core)
	if err != nil {
		t.Fatal(err)
	}
	p := &nativePlatform{id: "test", source: "source", rows: []db.Session{{ID: "native", Directory: "/stored"}}}
	a, err := New(ctx, p, store, statev2test.Open(t), "owner")
	if err != nil {
		t.Fatal(err)
	}
	row, err := a.canonical(ctx, "native")
	if err != nil {
		t.Fatalf("new catalogue binding: %+v %v", row, err)
	}
	count := func(a *Adapter, want [2]int) {
		t.Helper()
		observations := map[string]platforms.LiveState{}
		err := a.backgroundObservations(ctx, observations)
		live := observations["native"]
		if err != nil || [2]int{live.BackgroundTaskCount, live.BackgroundServiceCount} != want {
			t.Fatalf("%s/%s want %v: %+v %v", a.owner, a.source.SourceKey, want, live, err)
		}
	}
	a.observeBackground(benchmarkBackgroundEvent("native", 1), "")
	count(a, [2]int{1, 0})
	if err := writer.SetBackgroundLifecycle(ctx, row.ID, "shell", "service"); err != nil {
		t.Fatal(err)
	}
	count(a, [2]int{1, 1})
	for _, scope := range [][2]string{{"other-owner", a.source.SourceKey}, {a.owner, "other-source"}} {
		other, err := New(ctx, &nativePlatform{id: a.ID(), source: scope[1]}, a.store, a.history, scope[0])
		if err != nil {
			t.Fatal(err)
		}
		other.observeBackground(benchmarkBackgroundEvent("native", 1), "")
		count(other, [2]int{1, 0})
	}
	if err := writer.Scrub(ctx, sessioncatalog.Source{OwnerID: a.owner, Platform: a.source.Platform, SourceKey: a.source.SourceKey}, "native"); err != nil {
		t.Fatal(err)
	}
	count(a, [2]int{1, 0})
}

func TestSidebarCachedLeaseCannotRenewSupersededGeneration(t *testing.T) {
	a, p, id := storedFixture(t)
	a.native = &sidebarNative{nativePlatform: p, t: t}
	w := &sidebarWorker{adapter: a}
	ctx := t.Context()
	if err := w.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer w.Close(ctx)
	if err := w.snapshot(ctx); err != nil {
		t.Fatal(err)
	}
	if err := a.history.BeginSidebarGeneration(ctx, a.observationScope(), "replacement"); err != nil {
		t.Fatal(err)
	}
	w.leaseUntil = time.Now().Add(time.Second)
	for range 2 { // Old lease renewal and then old replacement must both fail.
		if err := w.snapshot(ctx); !errors.Is(err, statev2.ErrConflict) {
			t.Fatalf("stale worker got %v, want conflict", err)
		}
	}
	row, err := a.SidebarSession(ctx, id)
	if err != nil || row.LiveConnection || row.Status == db.StatusBusy {
		t.Fatalf("old worker revived a replaced generation: %+v %v", row, err)
	}
}
