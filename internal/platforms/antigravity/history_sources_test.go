package antigravity

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/state"
	"github.com/ocman/ocman/internal/testutil"
)

func TestPrivateHistoryWithoutExecutionBinding(t *testing.T) {
	p, external := newTestPlatform(t)
	ctx := t.Context()
	const privateOnlyID = "90b0d0e0-9c64-4e16-b9f0-d4273f6b6af4"
	seedConversation(t, p.runtime.root, privateOnlyID, "Private only")
	seedConversation(t, p.runtime.root, managedID, "Private copy")
	seedConversation(t, external, managedID, "Standalone copy")
	seedConversation(t, external, standaloneID, "Standalone only")
	want := map[string]string{privateOnlyID: "Private only", managedID: "Private copy", standaloneID: "Standalone only"}
	entries, err := p.HistoryInventory(ctx)
	if err != nil || len(entries) != len(want) {
		t.Fatalf("inventory: %+v, %v", entries, err)
	}
	for _, entry := range entries {
		snap, err := p.HistorySnapshot(ctx, entry.ID)
		if err != nil {
			t.Errorf("snapshot for %s: %v", entry.ID, err)
		} else if snap.Session.Title != want[entry.ID] || snap.Version != entry.Version {
			t.Errorf("snapshot for %s: title %q, want %q; version matches inventory: %t", entry.ID, snap.Session.Title, want[entry.ID], snap.Version == entry.Version)
		}
		if meta, err := p.SessionIdentityMetadata(ctx, entry.ID); err != nil || meta.Title != want[entry.ID] {
			t.Errorf("metadata for %s: %+v, %v", entry.ID, meta, err)
		}
		if life, err := p.SessionLifecycle(ctx, entry.ID); err != nil || !life.ReadOnly || life.LatestMessageRole != "user" {
			t.Errorf("lifecycle for %s: %+v, %v", entry.ID, life, err)
		}
	}
	if err := p.SendMessage(ctx, platforms.SendMessageRequest{SessionID: privateOnlyID, Message: "do not send"}); !errors.Is(err, platforms.ErrUnsupported) {
		t.Fatalf("send without execution binding: %v", err)
	}
}

func TestHistoryReadDoesNotUseStandaloneCopyIfPrivateIndexIsMissing(t *testing.T) {
	p, external := newTestPlatform(t)
	seedConversation(t, p.runtime.root, managedID, "Private")
	seedConversation(t, external, managedID, "Standalone copy")
	removeSummary(t, p.runtime.root)
	if snap, err := p.HistorySnapshot(t.Context(), managedID); snap != nil || !errors.Is(err, platforms.ErrHistoryUnavailable) {
		t.Fatalf("snapshot without private index: %+v, %v", snap, err)
	}
}

func TestVanishedPrivateStoreDoesNotUseStandaloneCopy(t *testing.T) {
	for _, bound := range []bool{false, true} {
		t.Run(fmt.Sprintf("binding=%t", bound), func(t *testing.T) {
			p, external := newTestPlatform(t)
			ctx := t.Context()
			// The duplicate itself has no binding in either case.
			seedConversation(t, external, standaloneID, "Standalone copy")
			seedConversation(t, p.runtime.root, standaloneID, "Private")
			if bound {
				bindTestConversation(t, p)
			} else if snap, err := p.HistorySnapshot(ctx, standaloneID); err != nil || snap.Session.Title != "Private" {
				t.Fatalf("initial private snapshot: %+v, %v", snap, err)
			}
			if err := os.Rename(p.runtime.root, p.runtime.root+"-offline"); err != nil {
				t.Fatal(err)
			}
			reopened, err := NewManaged(ctx, Config{Root: external, DataDir: filepath.Dir(p.runtime.stateDir), State: p.runtime.state})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(reopened.Close)
			if snap, err := reopened.HistorySnapshot(ctx, standaloneID); snap != nil || !errors.Is(err, platforms.ErrHistoryUnavailable) {
				t.Errorf("snapshot after private store disappeared: %+v, %v", snap, err)
			}
			if rows, err := reopened.HistoryInventory(ctx); rows != nil || !errors.Is(err, platforms.ErrHistoryUnavailable) {
				t.Errorf("inventory after private store disappeared: %+v, %v", rows, err)
			}
		})
	}
}

// A store that has recorded conversations but has no readable summary index
// is incomplete, not empty: an empty inventory would let ingestion delete
// every session it imported from that store.
func TestHistoryInventoryFailsClosedWithoutSummaryIndex(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(t *testing.T, p *Platform, external string)
	}{
		{"standalone transcripts", func(t *testing.T, p *Platform, external string) {
			seedConversation(t, external, standaloneID, "Standalone")
			removeSummary(t, external)
		}},
		{"managed transcripts", func(t *testing.T, p *Platform, _ string) {
			seedConversation(t, p.runtime.root, managedID, "Managed")
			removeSummary(t, p.runtime.root)
		}},
		{"managed binding", func(t *testing.T, p *Platform, _ string) {
			bindTestConversation(t, p)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, external := newTestPlatform(t)
			tc.setup(t, p, external)
			if rows, err := p.HistoryInventory(t.Context()); !errors.Is(err, platforms.ErrHistoryUnavailable) {
				t.Fatalf("inventory without summary index: %+v %v", rows, err)
			}
		})
	}
}

// The supervisor creates its lock and temporary binding files before any
// session exists. They are not evidence of recorded history.
func TestSupervisorFilesDoNotHideFreshHistory(t *testing.T) {
	p, external := newTestPlatform(t)
	dir := filepath.Join(p.runtime.stateDir, fmt.Sprintf("managed-%x", sha256.Sum256([]byte(p.runtime.root))))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"lock", ".binding-123"} {
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	seedConversation(t, external, standaloneID, "Standalone")
	if rows, err := p.HistoryInventory(t.Context()); err != nil || len(rows) != 1 || rows[0].ID != standaloneID {
		t.Fatalf("inventory with only supervisor files: %+v %v", rows, err)
	}
}

func removeSummary(t *testing.T, root string) {
	t.Helper()
	if err := os.Remove(filepath.Join(root, "conversation_summaries.db")); err != nil {
		t.Fatal(err)
	}
}

func TestCloseRemovesPrivateSummaryCopies(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	copies := func() []string {
		matches, err := filepath.Glob(filepath.Join(tmp, "ocman-antigravity-index-*"))
		if err != nil {
			t.Fatal(err)
		}
		return matches
	}
	p, external := newTestPlatform(t)
	seedConversation(t, external, standaloneID, "Standalone")
	seedConversation(t, p.runtime.root, managedID, "Managed")
	if rows, err := p.HistoryInventory(t.Context()); err != nil || len(rows) != 2 {
		t.Fatalf("inventory: %+v %v", rows, err)
	}
	if n := len(copies()); n != 2 {
		t.Fatalf("expected a private copy per store, found %d", n)
	}
	p.Close()
	if left := copies(); len(left) != 0 {
		t.Fatalf("private summary copies left after Close: %v", left)
	}

	root := filepath.Join(t.TempDir(), "standalone")
	seedConversation(t, root, standaloneID, "Standalone")
	standalone, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := standalone.HistoryInventory(t.Context()); err != nil || len(copies()) != 1 {
		t.Fatalf("standalone inventory: %v %v", copies(), err)
	}
	standalone.Close()
	if left := copies(); len(left) != 0 {
		t.Fatalf("standalone copy left after Close: %v", left)
	}
}

// A cold lifecycle read needs only the newest message, so it must not read
// (and fail on) earlier transcript records.
func TestColdLifecycleReadsOnlyTheTranscriptTail(t *testing.T) {
	p, external := newTestPlatform(t)
	seedConversation(t, external, standaloneID, "Standalone")
	path := filepath.Join(external, "brain", standaloneID, ".system_generated", "logs", "transcript.jsonl")
	tail := `{"step_index":1,"source":"USER_EXPLICIT","type":"USER_INPUT","created_at":"2026-12-08T15:46:29Z","content":"Again"}`
	if err := os.WriteFile(path, []byte("not a transcript record\n"+tail+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := p.HistorySnapshot(t.Context(), standaloneID); err == nil {
		t.Fatal("a full read accepted the damaged record")
	}
	life, err := p.SessionLifecycle(t.Context(), standaloneID)
	if err != nil || !life.ReadOnly || life.LatestMessageRole != "user" || life.LatestMessageID != standaloneID+":step:1" {
		t.Fatalf("cold lifecycle: %+v %v", life, err)
	}
}

// The canonical catalogue binds sessions to HistoryIdentity. Moving the
// standalone store must not re-key the private store's managed sessions.
func TestMovingStandaloneStoreKeepsManagedIdentity(t *testing.T) {
	root := testutil.ShortTempDir(t, "agm-")
	storage, err := state.Open(filepath.Join(root, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = storage.Close() })
	open := func(external string) *Platform {
		p, err := NewManaged(t.Context(), Config{Root: external, DataDir: root, State: storage})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(p.Close)
		return p
	}
	before := open(filepath.Join(root, "old"))
	seedConversation(t, before.runtime.root, managedID, "Managed")
	bindTestConversation(t, before)
	identity, err := before.HistoryIdentity(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	before.Close()

	after := open(filepath.Join(root, "new"))
	moved, err := after.HistoryIdentity(t.Context())
	if err != nil || moved != identity {
		t.Fatalf("identity after moving the standalone store: %+v %v, want %+v", moved, err, identity)
	}
	life, err := after.SessionLifecycle(t.Context(), managedID)
	if err != nil || life.ReadOnly {
		t.Fatalf("managed session after move: %+v %v", life, err)
	}
	if rows, err := after.HistoryInventory(t.Context()); err != nil || len(rows) != 1 || rows[0].ID != managedID {
		t.Fatalf("inventory after move: %+v %v", rows, err)
	}
}

// The configured path, not its symlink target, identifies the standalone
// store. After an unmount the link may dangle or lead somewhere empty; a
// restarted Ocman must still know the store once held history.
func TestRestartAfterSymlinkedStoreUnmounted(t *testing.T) {
	t.Run("dangling link refuses to construct", func(t *testing.T) {
		root, cfg := seenStandaloneStore(t, true)
		if err := os.RemoveAll(filepath.Join(root, "mount")); err != nil {
			t.Fatal(err)
		}
		if p, err := NewManaged(t.Context(), cfg); err == nil {
			p.Close()
			t.Fatal("constructed over a dangling standalone link")
		}
	})
	t.Run("link retargeted to an empty directory is unavailable", func(t *testing.T) {
		root, cfg := seenStandaloneStore(t, true)
		if err := os.RemoveAll(filepath.Join(root, "mount")); err != nil {
			t.Fatal(err)
		}
		empty := filepath.Join(root, "empty")
		if err := os.MkdirAll(empty, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(cfg.Root); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(empty, cfg.Root); err != nil {
			t.Fatal(err)
		}
		requireUnavailableAfterRestart(t, cfg)
	})
}

// Configuring an alias of a store seen through its direct path must still
// find the record once the mountpoint is empty.
func TestRestartWithAliasOfEmptiedMountpointIsUnavailable(t *testing.T) {
	root, cfg := seenStandaloneStore(t, false)
	if err := os.RemoveAll(cfg.Root); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(cfg.Root, 0o700); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(root, "alias")
	if err := os.Symlink(cfg.Root, alias); err != nil {
		t.Fatal(err)
	}
	cfg.Root = alias
	requireUnavailableAfterRestart(t, cfg)
}

// seenStandaloneStore records a standalone store holding one conversation,
// configured through a symlink or directly, and returns its configuration.
func seenStandaloneStore(t *testing.T, viaLink bool) (string, Config) {
	t.Helper()
	root := testutil.ShortTempDir(t, "ags-")
	storage, err := state.Open(filepath.Join(root, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = storage.Close() })
	mount := filepath.Join(root, "mount", "agy")
	seedConversation(t, mount, standaloneID, "Standalone")
	configured := mount
	if viaLink {
		configured = filepath.Join(root, "agy")
		if err := os.Symlink(mount, configured); err != nil {
			t.Fatal(err)
		}
	}
	cfg := Config{Root: configured, DataDir: root, State: storage}
	before, err := NewManaged(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer before.Close()
	if rows, err := before.HistoryInventory(t.Context()); err != nil || len(rows) != 1 {
		t.Fatalf("inventory: %+v %v", rows, err)
	}
	return root, cfg
}

func requireUnavailableAfterRestart(t *testing.T, cfg Config) {
	t.Helper()
	after, err := NewManaged(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(after.Close)
	if rows, err := after.HistoryInventory(t.Context()); !errors.Is(err, platforms.ErrHistoryUnavailable) {
		t.Fatalf("inventory after restart: %+v %v", rows, err)
	}
}

// A standalone store that once held conversations and is now missing may be
// unmounted; an empty inventory would delete every session imported from it.
func TestVanishedStandaloneStoreIsUnavailable(t *testing.T) {
	p, external := newTestPlatform(t)
	seedConversation(t, external, standaloneID, "Standalone")
	if rows, err := p.HistoryInventory(t.Context()); err != nil || len(rows) != 1 {
		t.Fatalf("inventory: %+v %v", rows, err)
	}
	if err := os.RemoveAll(external); err != nil {
		t.Fatal(err)
	}
	if rows, err := p.HistoryInventory(t.Context()); !errors.Is(err, platforms.ErrHistoryUnavailable) {
		t.Fatalf("inventory after the store vanished: %+v %v", rows, err)
	}
	// Running agy again recreates the store, which is then authoritative.
	if err := os.MkdirAll(filepath.Join(external, "brain"), 0o700); err != nil {
		t.Fatal(err)
	}
	seedConversation(t, external, managedID, "Recreated")
	if rows, err := p.HistoryInventory(t.Context()); err != nil || len(rows) != 1 || rows[0].ID != managedID {
		t.Fatalf("inventory of the recreated store: %+v %v", rows, err)
	}
}
