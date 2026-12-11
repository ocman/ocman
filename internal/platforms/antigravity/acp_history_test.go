package antigravity

import (
	"bufio"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	acp "github.com/coder/acp-go-sdk"
	"github.com/ocman/ocman/internal/platforms"
	acpexec "github.com/ocman/ocman/internal/platforms/acp"
	"github.com/ocman/ocman/internal/state"
	"github.com/ocman/ocman/internal/testutil"
	_ "modernc.org/sqlite"
)

// TestFakeAntigravityACPReader is a disposable ACP stdio server for testing
// Platform's external ACP history wiring without launching a real agy binary.
func TestFakeAntigravityACPReader(t *testing.T) {
	if os.Getenv("OCMAN_ANTIGRAVITY_FAKE_ACP") != "1" {
		return
	}
	mode := os.Args[len(os.Args)-1]
	if mode == "start-error" {
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	send := func(v any) {
		if err := enc.Encode(v); err != nil {
			os.Exit(1)
		}
	}
	scanner := bufio.NewScanner(os.Stdin)
	for scanner.Scan() {
		var m struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if err := json.Unmarshal(scanner.Bytes(), &m); err != nil {
			os.Exit(1)
		}
		reply := func(v any) { send(map[string]any{"jsonrpc": "2.0", "id": m.ID, "result": v}) }
		rpcError := func(code int, msg string) {
			send(map[string]any{"jsonrpc": "2.0", "id": m.ID, "error": map[string]any{"code": code, "message": msg}})
		}
		switch m.Method {
		case "initialize":
			caps := map[string]any{}
			if mode != "unsupported" {
				caps["loadSession"] = true
				caps["sessionCapabilities"] = map[string]any{"list": map[string]any{}, "close": map[string]any{}}
			}
			reply(map[string]any{
				"protocolVersion":   1,
				"agentInfo":         map[string]any{"name": "fake-agy", "version": "test"},
				"agentCapabilities": caps,
			})
		case "session/list":
			if mode == "list-error" {
				rpcError(-32603, "temporary failure")
				continue
			}
			title := "ACP Title"
			updated := "2026-12-11T15:00:00Z"
			reply(acp.ListSessionsResponse{
				Sessions: []acp.SessionInfo{{SessionId: standaloneID, Cwd: "/workspace", Title: &title, UpdatedAt: &updated}},
			})
		case "session/load":
			if mode == "load-error" {
				rpcError(-32603, "load failed")
				continue
			}
			sid := acp.SessionId(standaloneID)
			send(map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": acp.SessionNotification{
				SessionId: sid, Update: acp.UpdateUserMessageText("hello from acp"),
			}})
			send(map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": acp.SessionNotification{
				SessionId: sid, Update: acp.UpdateAgentThoughtText("thinking"),
			}})
			send(map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": acp.SessionNotification{
				SessionId: sid, Update: acp.StartToolCall("t1", "Read", acp.WithStartKind(acp.ToolKindRead), acp.WithStartStatus(acp.ToolCallStatusCompleted)),
			}})
			reply(map[string]any{"sessionId": standaloneID})
		case "session/close":
			reply(map[string]any{})
		default:
			rpcError(-32601, "unknown method")
		}
	}
	os.Exit(0)
}

func fakeACPReaderFactory(t *testing.T, mode string, recordedRoot *string) func(string, string, string) *acpexec.HistoryReader {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return func(_ string, standaloneRoot, version string) *acpexec.HistoryReader {
		if recordedRoot != nil {
			*recordedRoot = standaloneRoot
		}
		return acpexec.NewHistoryReader(acpexec.HistoryConfig{
			PlatformID: ID,
			SourceKey:  standaloneRoot,
			Name:       "Antigravity",
			Options: acpexec.Options{
				Command: acpexec.Command{
					Executable: exe,
					Args:       []string{"-test.run=^TestFakeAntigravityACPReader$", "--", mode},
				},
				Dir:     t.TempDir(),
				Env:     testutil.IsolatedEnv("OCMAN_ANTIGRAVITY_FAKE_ACP=1"),
				Version: version,
			},
			IdleTimeout: 50 * time.Millisecond,
		})
	}
}

func seedStandaloneWithParent(t *testing.T, root, id, parentID string) {
	t.Helper()
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	conn, err := sql.Open("sqlite", filepath.Join(root, "conversation_summaries.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := conn.Exec(`CREATE TABLE IF NOT EXISTS conversation_summaries (
		conversation_id TEXT PRIMARY KEY,
		title TEXT,
		preview TEXT,
		last_modified_time TEXT,
		workspace_uris TEXT,
		parent_conversation_id TEXT,
		last_user_input_time TEXT
	)`); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(`INSERT INTO conversation_summaries VALUES
		(?, 'Native Title', '', '2026-12-11 14:55:00+00:00', '["file:///workspace"]', ?, '2026-12-11 14:00:00+00:00')`, id, parentID); err != nil {
		t.Fatal(err)
	}
}

func TestExternalACPHistoryResolvesSymlinkAndPreservesNativeMetadata(t *testing.T) {
	root := testutil.ShortTempDir(t, "agacp-")
	storage, err := state.Open(filepath.Join(root, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = storage.Close() })

	realStore := filepath.Join(root, "real-store")
	seedStandaloneWithParent(t, realStore, standaloneID, "parent-conv-1")
	// Seed an earlier transcript step (13:00Z, before last_user_input_time 14:00Z)
	// to verify ACP enrichment preserves the authoritative creation time.
	txDir := filepath.Join(realStore, "brain", standaloneID, ".system_generated", "logs")
	if err := os.MkdirAll(txDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(txDir, "transcript.jsonl"), []byte(
		`{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-12-11T13:00:00Z","content":"first turn"}`+"\n",
	), 0o600); err != nil {
		t.Fatal(err)
	}
	aliasStore := filepath.Join(root, "alias-store")
	if err := os.Symlink(realStore, aliasStore); err != nil {
		t.Fatal(err)
	}

	bin := filepath.Join(root, "bin")
	if err := os.MkdirAll(bin, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "agy"), []byte("#!/bin/sh\necho 1.5.25\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	prev := newACPHistoryReader
	var capturedRoot string
	newACPHistoryReader = fakeACPReaderFactory(t, "ok", &capturedRoot)
	t.Cleanup(func() { newACPHistoryReader = prev })

	p, err := NewManaged(t.Context(), Config{Root: aliasStore, DataDir: root, State: storage, Version: "test"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)

	wantReal, err := filepath.EvalSymlinks(realStore)
	if err != nil {
		t.Fatal(err)
	}
	if capturedRoot != wantReal {
		t.Fatalf("ACP reader root = %q, want resolved %q", capturedRoot, wantReal)
	}

	entries, err := p.HistoryInventory(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].ID != standaloneID {
		t.Fatalf("entries = %+v", entries)
	}

	snap, err := p.HistorySnapshot(t.Context(), standaloneID)
	if err != nil {
		t.Fatal(err)
	}
	if snap.Version != entries[0].Version {
		t.Fatalf("snapshot version %q != inventory version %q", snap.Version, entries[0].Version)
	}
	if snap.Session.ParentID != "parent-conv-1" {
		t.Fatalf("ParentID = %q, want parent-conv-1", snap.Session.ParentID)
	}
	wantFirstAt := time.Date(2026, 12, 11, 13, 0, 0, 0, time.UTC).UnixMilli()
	wantPromptAt := time.Date(2026, 12, 11, 14, 0, 0, 0, time.UTC).UnixMilli()
	if snap.Session.LastUserPromptAt != wantPromptAt || snap.Session.TimeCreated != wantFirstAt || snap.EstimatedCreatedAt {
		t.Fatalf("timestamps: created=%d (want %d), promptAt=%d (want %d), estimated=%v", snap.Session.TimeCreated, wantFirstAt, snap.Session.LastUserPromptAt, wantPromptAt, snap.EstimatedCreatedAt)
	}
	// Removing the native transcript leaves only an estimated creation time, so
	// EstimatedCreatedAt must stay true to avoid overwriting an earlier canonical date.
	if err := os.Remove(filepath.Join(txDir, "transcript.jsonl")); err != nil {
		t.Fatal(err)
	}
	estSnap, err := p.HistorySnapshot(t.Context(), standaloneID)
	if err != nil || !estSnap.EstimatedCreatedAt {
		t.Fatalf("snapshot without transcript: estimated=%v, err=%v", estSnap != nil && estSnap.EstimatedCreatedAt, err)
	}
	if len(snap.Messages) != 2 || len(snap.Parts) != 3 {
		t.Fatalf("messages=%d parts=%d, want 2 and 3", len(snap.Messages), len(snap.Parts))
	}
}

func TestExternalACPHistoryFallbackAndFailClosed(t *testing.T) {
	for _, tc := range []struct {
		name            string
		mode            string
		wantInvErr      bool
		wantSnapshotErr bool
	}{
		{"unsupported falls back cleanly to native", "unsupported", false, false},
		{"startup failure falls back cleanly to native before ACP commit", "start-error", false, false},
		{"list failure fails closed", "list-error", true, false},
		{"load failure fails closed without cross-representation fallback", "load-error", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := testutil.ShortTempDir(t, "agfb-")
			storage, err := state.Open(filepath.Join(root, "state.db"))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = storage.Close() })

			store := filepath.Join(root, "store")
			seedStandaloneWithParent(t, store, standaloneID, "")

			bin := filepath.Join(root, "bin")
			if err := os.MkdirAll(bin, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(bin, "agy"), []byte("#!/bin/sh\necho 1.5.25\n"), 0o700); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

			prev := newACPHistoryReader
			newACPHistoryReader = fakeACPReaderFactory(t, tc.mode, nil)
			t.Cleanup(func() { newACPHistoryReader = prev })

			p, err := NewManaged(t.Context(), Config{Root: store, DataDir: root, State: storage, Version: "test"})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(p.Close)

			entries, invErr := p.HistoryInventory(t.Context())
			if tc.wantInvErr {
				if !errors.Is(invErr, platforms.ErrHistoryUnavailable) {
					t.Fatalf("inventory err = %v, want ErrHistoryUnavailable", invErr)
				}
				return
			}
			if invErr != nil || len(entries) != 1 {
				t.Fatalf("inventory = %+v, %v", entries, invErr)
			}

			snap, snapErr := p.HistorySnapshot(t.Context(), standaloneID)
			if tc.wantSnapshotErr {
				if !errors.Is(snapErr, platforms.ErrHistoryUnavailable) {
					t.Fatalf("snapshot err = %v, want ErrHistoryUnavailable", snapErr)
				}
				return
			}
			if snapErr != nil || snap.Version != entries[0].Version {
				t.Fatalf("snapshot = %+v (err=%v), want version %q", snap, snapErr, entries[0].Version)
			}
		})
	}
}

func TestCommittedACPStoreDoesNotFallBackToPartialNativeWrites(t *testing.T) {
	root := testutil.ShortTempDir(t, "agpin-")
	storage, err := state.Open(filepath.Join(root, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = storage.Close() })

	store := filepath.Join(root, "store")
	seedStandaloneWithParent(t, store, standaloneID, "")

	bin := filepath.Join(root, "bin")
	if err := os.MkdirAll(bin, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "agy"), []byte("#!/bin/sh\necho 1.5.25\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	prev := newACPHistoryReader
	t.Cleanup(func() { newACPHistoryReader = prev })

	// Listing alone (without committing any ACP snapshot) must NOT fence native fallback.
	newACPHistoryReader = fakeACPReaderFactory(t, "load-error", nil)
	p0, err := NewManaged(t.Context(), Config{Root: store, DataDir: root, State: storage, Version: "test"})
	if err != nil {
		t.Fatal(err)
	}
	if entries, err := p0.HistoryInventory(t.Context()); err != nil || len(entries) != 1 {
		p0.Close()
		t.Fatalf("list-only ACP inventory = %+v, %v", entries, err)
	}
	if _, err := p0.HistorySnapshot(t.Context(), standaloneID); !errors.Is(err, platforms.ErrHistoryUnavailable) {
		p0.Close()
		t.Fatalf("failed load = %v, want ErrHistoryUnavailable", err)
	}
	p0.Close()
	newACPHistoryReader = nil
	pFallback, err := NewManaged(t.Context(), Config{Root: store, DataDir: root, State: storage, Version: "test"})
	if err != nil {
		t.Fatal(err)
	}
	if entries, err := pFallback.HistoryInventory(t.Context()); err != nil || len(entries) != 1 {
		pFallback.Close()
		t.Fatalf("native fallback before ACP commit = %+v, %v", entries, err)
	}
	pFallback.Close()

	// Once ACP content is actually committed via HistoryCommitted, the fence is set.
	newACPHistoryReader = fakeACPReaderFactory(t, "ok", nil)
	p1, err := NewManaged(t.Context(), Config{Root: store, DataDir: root, State: storage, Version: "test"})
	if err != nil {
		t.Fatal(err)
	}
	snap, err := p1.HistorySnapshot(t.Context(), standaloneID)
	if err != nil {
		p1.Close()
		t.Fatal(err)
	}
	if err := p1.HistoryCommitted(t.Context(), standaloneID, snap); err != nil {
		p1.Close()
		t.Fatal(err)
	}
	p1.Close()

	// Losing ACP capability later must fail closed instead of switching to partial native writes.
	newACPHistoryReader = fakeACPReaderFactory(t, "unsupported", nil)
	p2, err := NewManaged(t.Context(), Config{Root: store, DataDir: root, State: storage, Version: "test"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p2.Close)
	if _, err := p2.HistoryInventory(t.Context()); !errors.Is(err, platforms.ErrHistoryUnavailable) {
		t.Fatalf("inventory after losing ACP capability = %v, want ErrHistoryUnavailable", err)
	}
	if _, err := p2.HistorySnapshot(t.Context(), standaloneID); !errors.Is(err, platforms.ErrHistoryUnavailable) {
		t.Fatalf("snapshot after losing ACP capability = %v, want ErrHistoryUnavailable", err)
	}

	// Removing the ACP reader must also fail closed for standalone, while still
	// returning managed rows as a deferred inventory so managed polling continues.
	seedConversation(t, p2.runtime.root, managedID, "Managed")
	newACPHistoryReader = nil
	p3, err := NewManaged(t.Context(), Config{Root: store, DataDir: root, State: storage, Version: "test"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p3.Close)
	rows, err := p3.HistoryInventory(t.Context())
	var deferred *platforms.HistoryDeferred
	if !errors.As(err, &deferred) || deferred.Count != 1 || !errors.Is(err, platforms.ErrHistoryUnavailable) ||
		len(rows) != 1 || rows[0].ID != managedID {
		t.Fatalf("deferred managed inventory = %+v, %v", rows, err)
	}
	if _, err := p3.HistorySnapshot(t.Context(), standaloneID); !errors.Is(err, platforms.ErrHistoryUnavailable) {
		t.Fatalf("snapshot with nil ACP reader = %v, want ErrHistoryUnavailable", err)
	}
	matches, err := filepath.Glob(filepath.Join(root, "antigravity", "*.seen"))
	if err != nil || len(matches) != 0 {
		t.Fatalf("unexpected .seen marker files on disk: %v (%v)", matches, err)
	}
}

func TestLegacyStandaloneSeenFileFailsClosedAfterUpgrade(t *testing.T) {
	root := testutil.ShortTempDir(t, "agleg-")
	storage, err := state.Open(filepath.Join(root, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = storage.Close() })

	unmounted := filepath.Join(root, "unmounted-store")
	p, err := NewManaged(t.Context(), Config{Root: unmounted, DataDir: root, State: storage, Version: "test"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)

	legacy := filepath.Join(p.runtime.stateDir, fmt.Sprintf("standalone-%x.seen", sha256.Sum256([]byte(filepath.Clean(unmounted)))))
	if err := os.WriteFile(legacy, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := p.HistoryInventory(t.Context()); !errors.Is(err, platforms.ErrHistoryUnavailable) {
		t.Fatalf("unmounted store with legacy .seen = %v, want ErrHistoryUnavailable", err)
	}
	// Removing the legacy file after migration still fails closed via SQLite.
	if err := os.Remove(legacy); err != nil {
		t.Fatal(err)
	}
	if _, err := p.HistoryInventory(t.Context()); !errors.Is(err, platforms.ErrHistoryUnavailable) {
		t.Fatalf("unmounted store after SQLite migration = %v, want ErrHistoryUnavailable", err)
	}

	// A non-ErrNotExist Lstat error (such as ENOTDIR when stateDir is unreadable
	// as a directory) must fail closed even with no SQLite marker.
	unmounted2 := filepath.Join(root, "unmounted-store-2")
	p2, err := NewManaged(t.Context(), Config{Root: unmounted2, DataDir: root, State: storage, Version: "test"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p2.Close)
	notDir := filepath.Join(root, "not-a-dir")
	if err := os.WriteFile(notDir, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	p2.runtime.stateDir = notDir
	if _, err := p2.runtime.externalInventory(t.Context(), p2.external, nil); !errors.Is(err, platforms.ErrHistoryUnavailable) || !errors.Is(err, syscall.ENOTDIR) {
		t.Fatalf("legacy marker lookup error = %v, want ErrHistoryUnavailable + ENOTDIR", err)
	}
}
