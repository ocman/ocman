package remote

import (
	"context"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/hostsvc"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/state"
	"github.com/ocman/ocman/internal/state/statetest"
	"github.com/ocman/ocman/internal/testutil"
)

// waitForRegister polls until the compound platform id appears in reg.
func waitForRegister(t *testing.T, reg *platforms.Registry, id string) {
	t.Helper()
	testutil.WaitFor(t, 3*time.Second, "platform "+id+" to register", func() bool {
		_, ok := reg.Get(platforms.ID(id))
		return ok
	})
}

func TestManager_EnabledRemotesAndInventoryLoop(t *testing.T) {
	remoteReg := platforms.NewRegistry()
	remoteReg.Register(&fakePlatform{id: "opencode"})
	addr := startRealRemote(t, "tok", "abc123", remoteReg)

	store := statetest.Open(t)
	mgr := NewManager(platforms.NewRegistry(), hostsvc.NewRouter(localStubHost{}), store, "opencode")
	t.Cleanup(mgr.Stop)
	ctx := context.Background()
	if _, err := mgr.Add(t.Context(), addr, "tok", "Box"); err != nil {
		t.Fatal(err)
	}
	waitForRegister(t, mgr.registry, "r-abc123:opencode")

	enabled := mgr.EnabledRemotes()
	if len(enabled) != 1 || enabled[0].RemoteID != "abc123" || enabled[0].Platform != "r-abc123:opencode" {
		t.Fatalf("EnabledRemotes = %+v", enabled)
	}
	if enabled[0].RemoteName != "Box" {
		t.Errorf("RemoteName = %q, want Box", enabled[0].RemoteName)
	}
	deadline := time.Now().Add(time.Second)
	for mgr.soleInventoryOwner("/home/u/app") != "abc123" && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if got := mgr.soleInventoryOwner("/home/u/app"); got != "abc123" {
		t.Fatalf("connect-time inventory was not refreshed: owner = %q", got)
	}

	// RunInventoryLoop ticks at least once then exits on ctx cancel.
	loopCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { mgr.RunInventoryLoop(loopCtx, 10*time.Millisecond); close(done) }()
	time.Sleep(40 * time.Millisecond)
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("RunInventoryLoop did not exit on cancel")
	}
}

func TestManager_InventoryLoopKeepsRoutingInventoryFreshWithoutProjectsDemand(t *testing.T) {
	mgr := newInvManager(t)
	var calls atomic.Int32
	mgr.refreshInventories = func(context.Context) { calls.Add(1) }
	ctx, cancel := context.WithCancel(context.Background())
	go mgr.RunInventoryLoop(ctx, time.Millisecond)
	// Poll instead of a fixed sleep: a loaded CI runner can starve a 1ms
	// ticker for longer than any sleep we'd pick.
	deadline := time.Now().Add(2 * time.Second)
	for calls.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	cancel()
	if got := calls.Load(); got == 0 {
		t.Fatal("routing inventory stopped without projects demand")
	}

	before := calls.Load()
	mgr.RefreshInventories(context.Background())
	if got := calls.Load(); got != before {
		t.Fatalf("explicit refresh used periodic test callback: got %d, want %d", got, before)
	}
}

// TestManager_RemoveEvictsInventory pins that removing a remote also
// drops its cached project inventory. Otherwise resolveDir keeps
// returning the dead remote ID, ForDir degrades that to local, and
// dir-scoped actions silently run on the hub instead.
func TestManager_RemoveEvictsInventory(t *testing.T) {
	remoteReg := platforms.NewRegistry()
	remoteReg.Register(&fakePlatform{id: "opencode"})
	addr := startRealRemote(t, "tok", "abc123", remoteReg)

	store := statetest.Open(t)
	mgr := NewManager(platforms.NewRegistry(), hostsvc.NewRouter(localStubHost{}), store, "opencode")
	t.Cleanup(mgr.Stop)
	id, err := mgr.Add(t.Context(), addr, "tok", "Box")
	if err != nil {
		t.Fatal(err)
	}
	waitForRegister(t, mgr.registry, "r-abc123:opencode")
	mgr.RefreshInventories(context.Background())
	if got := mgr.soleInventoryOwner("/home/u/app"); got != "abc123" {
		t.Fatalf("precondition: inventory owner = %q, want abc123", got)
	}

	if err := mgr.Remove(t.Context(), id); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	if got := mgr.soleInventoryOwner("/home/u/app"); got != "" {
		t.Errorf("inventory owner after Remove = %q; want local (stale inventory not evicted)", got)
	}
}

func TestDisplayNameFallbacks(t *testing.T) {
	if got := displayName(state.Remote{DisplayName: "Name"}); got != "Name" {
		t.Errorf("got %q", got)
	}
	if got := displayName(state.Remote{Hostname: "host"}); got != "host" {
		t.Errorf("got %q", got)
	}
	if got := displayName(state.Remote{Address: "a:1"}); got != "a:1" {
		t.Errorf("got %q", got)
	}
}

func newInvManager(t *testing.T) *Manager {
	t.Helper()
	m := NewManager(platforms.NewRegistry(), hostsvc.NewRouter(localStubHost{}), nil, "opencode")
	return m
}

// resolveTargets resolves dir's project identity from origin, as the
// resolve-targets handler does from a checkout's upstream.
func resolveTargets(m *Manager, dir, origin string, local []ProjectIdentity) []TargetCandidate {
	source := db.ProjectStats{Directory: dir}
	if origin != "" {
		source.UpstreamKeys = []string{NormalizeProjectIdentity(origin, dir)}
	}
	return m.ResolveProjectTargets(source, local)
}

func TestManager_ResolveTargets(t *testing.T) {
	m := newInvManager(t)
	// Seed remote inventory: remote "abc" has the github.com/org/repo project.
	m.invMu.Lock()
	m.inventory["abc"] = []ProjectIdentity{
		{Key: "github.com/org/repo", Origin: "https://github.com/org/repo", Dir: "/remote/repo"},
	}
	m.invMu.Unlock()

	local := []ProjectIdentity{
		{Key: "github.com/org/repo", Origin: "git@github.com:org/repo.git", Dir: "/local/repo"},
	}

	// Same origin on both -> two candidates (local + remote).
	cands := resolveTargets(m, "/local/repo", "git@github.com:org/repo.git", local)
	if len(cands) != 2 {
		t.Fatalf("expected 2 candidates, got %d: %+v", len(cands), cands)
	}
	var haveLocal, haveRemote bool
	for _, c := range cands {
		if c.RemoteID == "local" {
			haveLocal = true
		}
		if c.RemoteID == "abc" {
			haveRemote = true
			// Cached project inventory is not an authenticated live account
			// advertisement. A disconnected owner must not invent a platform.
			if c.Platform != "" {
				t.Errorf("remote candidate platform = %q", c.Platform)
			}
		}
	}
	if !haveLocal || !haveRemote {
		t.Fatalf("missing candidate: local=%v remote=%v", haveLocal, haveRemote)
	}

	// A project only the local has -> one candidate.
	one := resolveTargets(m, "/local/other", "git@github.com:org/other.git",
		[]ProjectIdentity{{Key: "github.com/org/other", Dir: "/local/other"}})
	if len(one) != 1 || one[0].RemoteID != "local" {
		t.Fatalf("expected 1 local candidate, got %+v", one)
	}

	// Unknown project -> zero candidates.
	none := resolveTargets(m, "/nowhere", "", nil)
	if len(none) != 0 {
		t.Fatalf("expected 0 candidates, got %+v", none)
	}
}

// Inference may only leave the hub when one remote alone can be meant:
// running an action on the wrong machine is worse than failing locally.
func TestManager_ResolveDirOnlyPicksAnUnambiguousRemote(t *testing.T) {
	onHub, missing := t.TempDir(), filepath.Join(t.TempDir(), "gone")
	// A path that cannot be inspected may still be a hub checkout.
	unreadable := filepath.Join(t.TempDir(), "loop")
	if err := os.Symlink(unreadable, unreadable); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, dir, want string
		inventory       map[string][]ProjectIdentity
	}{
		{"one remote", missing, "abc", map[string][]ProjectIdentity{"abc": {{Dir: missing}}, "def": {{Dir: "/other"}}}},
		{"one remote listing it twice", missing, "abc", map[string][]ProjectIdentity{"abc": {{Dir: missing, Platform: "a"}, {Dir: missing, Platform: "b"}}}},
		{"also on the hub", onHub, "", map[string][]ProjectIdentity{"abc": {{Dir: onHub}}}},
		{"unreadable on the hub", unreadable, "", map[string][]ProjectIdentity{"abc": {{Dir: unreadable}}}},
		{"two remotes", missing, "", map[string][]ProjectIdentity{"abc": {{Dir: missing}}, "def": {{Dir: missing}}}},
		{"no remote", missing, "", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := newInvManager(t)
			m.inventory = tc.inventory
			// Repeat: a map-order pick only shows up across calls.
			got := map[string]int{}
			for range 200 {
				got[m.resolveDir(tc.dir)]++
			}
			if len(got) != 1 || got[tc.want] != 200 {
				t.Fatalf("owners = %v, want only %q", got, tc.want)
			}
		})
	}
}
