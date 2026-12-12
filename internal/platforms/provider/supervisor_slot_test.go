package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/ocruntime"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/providerprotocol"
	"github.com/ocman/ocman/internal/state"
	"github.com/ocman/ocman/internal/state/statetest"
)

func TestSupervisorAndEndpointReloadIdle(t *testing.T) {
	f := newFake(t, allCapabilities())
	f.reply("GET", "/sessions", []db.Session{{ID: "s1", Status: db.StatusDone}})
	f.reply("GET", "/permissions", []platforms.LivePrompt{})
	f.reply("GET", "/questions", []platforms.LivePrompt{})
	if idle, err := EndpointReloadIdle(t.Context(), "unix://"+f.socket, "fake"); err != nil || !idle {
		t.Fatalf("idle=%v err=%v, want true nil", idle, err)
	}
	if idle, err := EndpointReloadIdle(t.Context(), "unix://"+f.socket, "other"); err == nil || idle {
		t.Fatalf("wrong platform idle=%v err=%v", idle, err)
	}
	f.reply("GET", "/permissions", []platforms.LivePrompt{{"id": "p1", "sessionID": "s1"}})
	if idle, err := EndpointReloadIdle(t.Context(), "unix://"+f.socket, "fake"); err != nil || idle {
		t.Fatalf("pending permission idle=%v err=%v", idle, err)
	}
	f.reply("GET", "/permissions", []platforms.LivePrompt{})
	f.reply("GET", "/questions", []platforms.LivePrompt{{"id": "q1", "sessionID": "s1"}})
	if idle, err := EndpointReloadIdle(t.Context(), "unix://"+f.socket, "fake"); err != nil || idle {
		t.Fatalf("pending question idle=%v err=%v", idle, err)
	}
	f.reply("GET", "/sessions", []db.Session{{ID: "s1", Status: db.StatusBusy}})
	if idle, err := EndpointReloadIdle(t.Context(), "unix://"+f.socket, "fake"); err != nil || idle {
		t.Fatalf("busy session idle=%v err=%v", idle, err)
	}
}

func TestForEachPersistedSupervisor(t *testing.T) {
	store := statetest.Open(t)
	f := newFake(t, allCapabilities())
	if err := store.UpsertManagedProvider(t.Context(), "fake", "/repo-live", state.ManagedInstance{Endpoint: "unix://" + f.socket, Kind: ocruntime.KindProviderTmux}); err != nil {
		t.Fatal(err)
	}
	if err := store.UpsertManagedProvider(t.Context(), "fake", "/repo-dead", state.ManagedInstance{Endpoint: "unix://" + filepath.Join(t.TempDir(), "gone"), Kind: ocruntime.KindProviderTmux}); err != nil {
		t.Fatal(err)
	}
	if err := store.UpsertManagedProvider(t.Context(), "fake", "/repo-skip", state.ManagedInstance{Endpoint: "unix://" + filepath.Join(t.TempDir(), "skip"), Kind: ocruntime.KindProviderTmux}); err != nil {
		t.Fatal(err)
	}
	var visited []string
	ok, err := ForEachPersistedSupervisor(t.Context(), "fake", store, &inventoryLiveness{alive: false},
		func(root string) bool { return root == "/repo-skip" },
		func(root string, _ *Adapter) (bool, error) {
			visited = append(visited, root)
			return true, nil
		})
	if err != nil || !ok || len(visited) != 1 || visited[0] != "/repo-live" {
		t.Fatalf("ok=%v err=%v visited=%v", ok, err, visited)
	}
	// Alive dead socket fails closed.
	if ok, err := ForEachPersistedSupervisor(t.Context(), "fake", store, &inventoryLiveness{alive: true},
		func(root string) bool { return root == "/repo-skip" },
		func(string, *Adapter) (bool, error) { return true, nil }); err == nil || ok {
		t.Fatalf("expected error for alive unreachable supervisor: ok=%v err=%v", ok, err)
	}
	// Early stop returns (false, nil).
	ok, err = ForEachPersistedSupervisor(t.Context(), "fake", store, &inventoryLiveness{alive: false},
		func(root string) bool { return root == "/repo-skip" },
		func(string, *Adapter) (bool, error) { return false, nil })
	if err != nil || ok {
		t.Fatalf("early stop ok=%v err=%v", ok, err)
	}
}

func TestEnsurePrivateRuntimeDir(t *testing.T) {
	owner := t.TempDir()
	got, err := EnsurePrivateRuntimeDir(owner, "test", "platform-connections", "cnx_1", "runtime")
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Lstat(got)
	if err != nil || !info.IsDir() || info.Mode().Perm() != 0o700 {
		t.Fatalf("dir info=%v err=%v", info, err)
	}
	// Idempotent second call.
	got2, err := EnsurePrivateRuntimeDir(owner, "test", "platform-connections", "cnx_1", "runtime")
	if err != nil || got2 != got {
		t.Fatalf("second call got=%q want=%q err=%v", got2, got, err)
	}
	// Rejects non-0700 permissions.
	if err := os.Chmod(got, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := EnsurePrivateRuntimeDir(owner, "test", "platform-connections", "cnx_1", "runtime"); err == nil {
		t.Fatal("accepted world-readable runtime dir")
	}
	// Rejects symlink component.
	target := t.TempDir()
	link := filepath.Join(owner, "link")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	if _, err := EnsurePrivateRuntimeDir(owner, "test", "link"); err == nil {
		t.Fatal("accepted symlink runtime dir")
	}
}

func TestMergeWorktreeRuntimeHelpers(t *testing.T) {
	base := []db.Session{{ID: "s1", Directory: "/repo"}}
	merged, err := MergeWorktreeRuntimeSessions(base, []db.Session{
		{ID: "s1", Directory: "/repo"},
		{ID: "s2", Directory: "/repo2"},
	}, "test")
	if err != nil || len(merged) != 2 {
		t.Fatalf("merged=%+v err=%v", merged, err)
	}
	if _, err := MergeWorktreeRuntimeSessions(base, []db.Session{{ID: "s1", Directory: "/other"}}, "test"); err == nil {
		t.Fatal("accepted disagreeing directory")
	}
	if _, err := MergeWorktreeRuntimeSessions(base, []db.Session{{ID: "", Directory: "/repo"}}, "test"); !errors.Is(err, platforms.ErrHistoryUnavailable) {
		t.Fatalf("missing ID err=%v", err)
	}

	out := db.SessionLifecycle{Directory: "/repo", Status: db.StatusDone, LatestMessageCreated: 10}
	life, err := MergeWorktreeRuntimeLifecycle(out, "s1", []db.Session{
		{ID: "s1", Directory: "/repo", Status: db.StatusDone, PendingPermission: true, TimeUpdated: 20},
	}, "test", false)
	if err != nil || life.Status != db.StatusWaiting || life.LatestMessageCreated != 20 {
		t.Fatalf("life=%+v err=%v", life, err)
	}
	life, err = MergeWorktreeRuntimeLifecycle(out, "s1", []db.Session{
		{ID: "s1", Directory: "/repo", Status: db.StatusDone, BackgroundTaskCount: 1, TimeUpdated: 30},
	}, "test", true)
	if err != nil || life.Status != db.StatusBusy || life.LatestMessageCreated != 30 {
		t.Fatalf("life=%+v err=%v", life, err)
	}
	if _, err := MergeWorktreeRuntimeLifecycle(out, "s1", []db.Session{
		{ID: "s1", Directory: "/other"},
	}, "test", false); err == nil {
		t.Fatal("accepted disagreeing lifecycle directory")
	}
}

func TestSupervisorSlotLifecycle(t *testing.T) {
	f := newFake(t, allCapabilities())
	f.reply("GET", "/permissions", []platforms.LivePrompt{{"id": "p1", "sessionID": "s1"}})
	f.reply("GET", "/questions", []platforms.LivePrompt{{"id": "q1", "sessionID": "s1"}})
	f.reply("POST", "/sessions/s1/abort", nil)

	slot := &SupervisorSlot{ExpectedID: "fake", LogPrefix: "fake"}
	if slot.Current() != nil || slot.Serving() != nil || slot.LiveStatus("s1") != nil {
		t.Fatal("fresh slot not empty")
	}
	if perms, err := slot.ListPermissions(t.Context(), "s1"); err != nil || len(perms) != 0 {
		t.Fatalf("empty permissions: %v %v", perms, err)
	}
	if err := slot.Abort(t.Context(), platforms.AbortRequest{SessionID: "s1"}); err != nil {
		t.Fatalf("empty abort: %v", err)
	}

	// ExpectedID mismatch fails closed.
	wrong := &SupervisorSlot{ExpectedID: "other", LogPrefix: "other"}
	if _, err := wrong.Attach(t.Context(), "unix://"+f.socket, false, true); err == nil {
		t.Fatal("accepted mismatched platform ID")
	}

	var gotEvent bool
	slot.SetEventHandler(func(providerprotocol.Event) { gotEvent = true })
	a, err := slot.Attach(t.Context(), "unix://"+f.socket, false, true)
	if err != nil || a == nil {
		t.Fatalf("attach: %v", err)
	}
	// Re-attaching the same endpoint/mode reuses the adapter.
	a2, err := slot.Attach(t.Context(), "unix://"+f.socket, false, true)
	if err != nil || a2 != a {
		t.Fatalf("idempotent attach: %p != %p (%v)", a2, a, err)
	}
	if slot.Serving() != a {
		t.Fatal("non-draining slot not serving")
	}
	slot.SetDraining(true)
	if slot.Serving() != nil {
		t.Fatal("draining slot still serving")
	}
	slot.SetDraining(false)

	if perms, err := slot.RefreshPermissions(t.Context(), "s1"); err != nil || len(perms) != 1 {
		t.Fatalf("refresh permissions: %v %v", perms, err)
	}
	if err := slot.Abort(t.Context(), platforms.AbortRequest{SessionID: "s1"}); err != nil {
		t.Fatalf("abort: %v", err)
	}

	watchCtx, cancelWatch := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- slot.WatchEvents(watchCtx, nil) }()
	cancelWatch()
	<-done
	_ = gotEvent

	detached, first := slot.BeginClose()
	if !first || detached != a {
		t.Fatalf("BeginClose: first=%v detached=%p", first, detached)
	}
	detached.Close()
	slot.Wait()
	if _, err := slot.Attach(t.Context(), "unix://"+f.socket, false, true); err == nil {
		t.Fatal("closed slot accepted Attach")
	}
	_ = http.StatusOK
}

func TestSupervisorSlotSingleWatcherAdmission(t *testing.T) {
	f := newFake(t, allCapabilities())
	var connections atomic.Int32
	connected := make(chan struct{}, 2)
	release := make(chan struct{})
	f.mu.Lock()
	f.events = func(w http.ResponseWriter, r *http.Request) {
		connections.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		flusher, _ := w.(http.Flusher)
		if flusher != nil {
			flusher.Flush()
		}
		select {
		case connected <- struct{}{}:
		default:
		}
		<-release
		ev := providerprotocol.Event{Type: "session.status", Properties: json.RawMessage(`{"sessionID":"s1","status":{"type":"busy"}}`)}
		data, _ := json.Marshal(ev)
		_, _ = fmt.Fprintf(w, "id: 1\ndata: %s\n\n", data)
		if flusher != nil {
			flusher.Flush()
		}
		<-r.Context().Done()
	}
	f.mu.Unlock()

	received := make(chan providerprotocol.Event, 4)
	slot := &SupervisorSlot{ExpectedID: "fake", LogPrefix: "test"}
	slot.SetEventHandler(func(ev providerprotocol.Event) { received <- ev })
	a, err := slot.Attach(t.Context(), "unix://"+f.socket, false, true)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		detached, _ := slot.BeginClose()
		if detached != nil {
			detached.Close()
		}
		slot.Wait()
	})
	_ = a

	ctx1, cancel1 := context.WithCancel(t.Context())
	defer cancel1()
	done1 := make(chan error, 1)
	go func() { done1 <- slot.WatchEvents(ctx1, nil) }()
	select {
	case <-connected:
	case <-time.After(3 * time.Second):
		t.Fatal("first watcher did not connect")
	}

	// Synchronously verify that a second watcher admission while the first
	// stream is active does not start a second watch goroutine.
	slot.mu.Lock()
	startedSecond := slot.startWatchLocked()
	slot.mu.Unlock()
	if startedSecond {
		t.Fatal("startWatchLocked admitted a second watcher while first stream was active")
	}

	// Run a second WatchEvents call synchronously with a cancelled context so
	// its full lock/admit path executes before we release the live stream.
	ctx2, cancel2 := context.WithCancel(t.Context())
	cancel2()
	if err := slot.WatchEvents(ctx2, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("second WatchEvents: got %v, want context.Canceled", err)
	}

	close(release)
	select {
	case ev := <-received:
		if ev.Type != "session.status" {
			t.Fatalf("unexpected event: %+v", ev)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("live event was not delivered")
	}
	if got := connections.Load(); got != 1 {
		t.Fatalf("expected single /events stream, got %d", got)
	}
	cancel1()
	<-done1
}
