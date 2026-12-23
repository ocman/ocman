package claudeprovider

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/db"
)

func TestHistoryInventoryIncludesCompletedChildren(t *testing.T) {
	config := fixture(t)
	index := openSynced(t, config)
	history := &HistoryReader{index: index}
	entries, err := history.Inventory(t.Context())
	if err != nil || len(entries) != 3 {
		t.Fatalf("complete inventory: %+v %v", entries, err)
	}
	snapshot, err := history.Snapshot(t.Context(), mainID)
	if err != nil || len(snapshot.Messages) != 4 || len(snapshot.Parts) == 0 {
		t.Fatalf("snapshot: %+v %v", snapshot, err)
	}
	child, err := history.Snapshot(t.Context(), childID)
	if err != nil || child.Session.ParentID != mainID || len(child.Messages) == 0 {
		t.Fatalf("child: %+v %v", child, err)
	}
	if _, err := history.Snapshot(t.Context(), "missing"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	entry, err := index.get(t.Context(), mainID)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(entry.Path, time.Now(), time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := history.Snapshot(t.Context(), mainID); !errors.Is(err, db.ErrHistoryChanged) {
		t.Fatalf("accepted stale transcript offsets: %v", err)
	}
	if err := index.Sync(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := history.Inventory(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := history.Snapshot(t.Context(), mainID); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(config, "projects"), filepath.Join(config, "offline")); err != nil {
		t.Fatal(err)
	}
	if _, err := history.Inventory(t.Context()); err == nil {
		t.Fatal("missing root became an authoritative empty inventory")
	}
}

func TestHistorySubagentHandback(t *testing.T) {
	const call = `{"type":"assistant","message":{"id":"msg_handback","stop_reason":"tool_use","content":[{"type":"tool_use","id":"handoff","name":"SubagentHandback","input":{}}]}}` + "\n"
	const success = `{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"handoff","content":[{"type":"text","text":"{\"success\":true,\"message\":\"Report delivered to your caller.\"}"}]}]}}` + "\n"
	const later = `{"type":"assistant","message":{"id":"msg_later","stop_reason":"tool_use","content":[{"type":"tool_use","id":"shell","name":"Bash","input":{}}]}}` + "\n"

	for _, tt := range []struct {
		name, tail string
		want       db.SessionStatus
	}{
		{"delivered", success, db.StatusDone},
		{"missing result", "", db.StatusInterrupted},
		{"failed result", strings.Replace(success, `true`, `false`, 1), db.StatusInterrupted},
		{"tool error", strings.Replace(success, `"type":"tool_result"`, `"type":"tool_result","is_error":true`, 1), db.StatusInterrupted},
		{"unrelated result", strings.Replace(success, `handoff`, `other`, 1), db.StatusInterrupted},
		{"later work", success + later, db.StatusInterrupted},
	} {
		t.Run(tt.name, func(t *testing.T) {
			config := fixture(t)
			project := filepath.Join(config, "projects")
			matches, err := filepath.Glob(filepath.Join(project, "*", mainID, "subagents", childID+".jsonl"))
			if err != nil || len(matches) != 1 {
				t.Fatalf("find child transcript: %v, %v", matches, err)
			}
			path := matches[0]
			if err := os.WriteFile(path, []byte(call), 0o600); err != nil {
				t.Fatal(err)
			}
			index := openSynced(t, config)
			if err := os.WriteFile(path, []byte(call+tt.tail), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := index.Sync(t.Context()); err != nil {
				t.Fatal(err)
			}
			history := &HistoryReader{index: index}
			child, err := history.Snapshot(t.Context(), childID)
			if err != nil {
				t.Fatal(err)
			}
			if got := child.Session.Status; got != tt.want {
				t.Fatalf("session status = %q, want %q (inferred %q)", got, tt.want, child.InferredStatus)
			}
		})
	}
}

func TestHistoryScansUninitializedInventoryAndCancelsBlockedReads(t *testing.T) {
	index, err := OpenIndex(filepath.Join(t.TempDir(), "index.db"), fixture(t))
	if err != nil {
		t.Fatal(err)
	}
	defer index.Close()
	history := &HistoryReader{index: index}
	if entries, err := history.Inventory(t.Context()); err != nil || len(entries) != 3 {
		t.Fatalf("uninitialized index inventory: %+v %v", entries, err)
	}
	index.mu.Lock()
	defer index.mu.Unlock()
	ctx, stop := context.WithTimeout(t.Context(), 10*time.Millisecond)
	defer stop()
	if _, err := history.Inventory(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("inventory waited beyond cancellation for index writer: %v", err)
	}
	if _, err := history.Snapshot(ctx, mainID); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("snapshot waited beyond cancellation for index writer: %v", err)
	}
	reader := historyContextReader{ctx: ctx, reader: strings.NewReader("must not read")}
	if n, err := reader.Read(make([]byte, 10)); n != 0 || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("cancelled transcript read: %d %v", n, err)
	}
}

func TestHistoryFailsClosedForInvalidTranscriptAndCancellation(t *testing.T) {
	index := openSynced(t, fixture(t))
	history := &HistoryReader{index: index}
	entry, err := index.get(t.Context(), mainID)
	if err != nil {
		t.Fatal(err)
	}
	// Keep the indexed size/mtime while introducing invalid JSON. The new
	// history reader must not inherit the renderer's best-effort line skipping.
	raw, err := os.ReadFile(entry.Path)
	if err != nil {
		t.Fatal(err)
	}
	raw[0] = '!'
	if err := os.WriteFile(entry.Path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	stamp := time.Unix(0, entry.Mtime)
	if err := os.Chtimes(entry.Path, stamp, stamp); err != nil {
		t.Fatal(err)
	}
	if _, err := history.Snapshot(t.Context(), mainID); err == nil {
		t.Fatal("invalid transcript silently dropped history")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := history.Inventory(ctx); err == nil {
		t.Fatal("read cancelled inventory")
	}
	if _, err := history.Snapshot(ctx, mainID); err == nil {
		t.Fatal("read cancelled snapshot")
	}
	index.Close()
	if _, err := history.Inventory(t.Context()); err == nil {
		t.Fatal("read closed inventory")
	}
	if _, err := history.Snapshot(t.Context(), mainID); err == nil {
		t.Fatal("read closed snapshot")
	}
}
