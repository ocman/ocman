package antigravityhistory_test

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"

	"github.com/ocman/ocman/internal/platforms"
	antigravityhistory "github.com/ocman/ocman/internal/platforms/antigravity/history"
)

func TestReadsExternalConversationTranscript(t *testing.T) {
	root, conn := nativeIndex(t)
	const id = "bc587aa5-f234-4b1e-9d04-3a1f8c2b9e41"
	if _, err := conn.Exec(`INSERT INTO conversation_summaries VALUES
		(?, 'Terminal session', '', '2026-12-08 15:46:28.242751+00:00', '["file:///workspace"]', '', '2026-12-08 15:46:28+00:00')`, id); err != nil {
		t.Fatal(err)
	}
	r, err := antigravityhistory.NewIndex(root)
	if err != nil {
		t.Fatal(err)
	}
	missing, err := r.HistorySnapshot(t.Context(), id)
	if err != nil || !missing.Partial || len(missing.Messages) != 0 {
		t.Fatalf("missing transcript = %+v, %v", missing, err)
	}
	version := func() string {
		t.Helper()
		entries, err := r.HistoryInventory(t.Context())
		if err != nil || len(entries) != 1 || entries[0].ID != id || entries[0].Version == "" {
			t.Fatalf("inventory = %+v, %v", entries, err)
		}
		return entries[0].Version
	}
	if got := version(); missing.Version != got {
		t.Fatalf("missing transcript snapshot version = %q, inventory = %q", missing.Version, got)
	}
	dir := filepath.Join(root, "brain", id, ".system_generated", "logs")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "transcript.jsonl")
	log := `{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-12-08T15:46:28Z","content":"<USER_REQUEST>\nSay OK.\n</USER_REQUEST>\n<ADDITIONAL_METADATA>\nprivate metadata\n</ADDITIONAL_METADATA>"}` + "\n" +
		`{"step_index":1,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-08T15:46:29Z","model":"gemini-test","input_tokens":10,"output_tokens":2,"content":"OK"}` + "\n"
	if err := os.WriteFile(path, []byte(log), 0o600); err != nil {
		t.Fatal(err)
	}
	snapshot, err := r.HistorySnapshot(t.Context(), id)
	if err != nil || len(snapshot.Messages) != 2 || len(snapshot.Parts) != 2 || snapshot.Session.TimeCreated == 0 {
		t.Fatalf("snapshot = %+v, %v", snapshot, err)
	}
	if got := version(); snapshot.Version != got || got == missing.Version {
		t.Fatalf("new transcript snapshot version = %q, inventory = %q, missing = %q", snapshot.Version, got, missing.Version)
	}
	for i, want := range []string{"Say OK.", "OK"} {
		var part struct{ Type, Text string }
		if err := json.Unmarshal(snapshot.Parts[i].Data, &part); err != nil || part.Type != "text" || part.Text != want || snapshot.Parts[i].MessageID != snapshot.Messages[i].ID {
			t.Fatalf("part = %+v, %v", part, err)
		}
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	replacement := filepath.Join(dir, "replacement")
	if err := os.WriteFile(replacement, []byte(strings.Replace(log, `"content":"OK"`, `"content":"NO"`, 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(replacement, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(replacement, path); err != nil {
		t.Fatal(err)
	}
	replaced := version()
	if replaced == snapshot.Version {
		t.Fatal("same-size, same-mtime replacement did not change inventory version")
	}
	if err := os.WriteFile(path, []byte(log+`{"step_index":2`), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := version(); got == replaced {
		t.Fatal("transcript append did not change inventory version")
	}
	if damaged, err := r.HistorySnapshot(t.Context(), id); err == nil || damaged != nil {
		t.Fatalf("incomplete transcript = %+v, %v", damaged, err)
	}
	if got := string(snapshot.Messages[1].Data); !strings.Contains(got, `"role":"assistant"`) || !strings.Contains(got, `"modelID":"gemini-test"`) {
		t.Fatalf("assistant metadata = %s", got)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if got := version(); got != missing.Version {
		t.Fatalf("removed transcript inventory version = %q, want %q", got, missing.Version)
	}
	outside := filepath.Join(t.TempDir(), "outside.jsonl")
	if err := os.WriteFile(outside, []byte(log), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, path); err != nil {
		t.Fatal(err)
	}
	if escaped, err := r.HistorySnapshot(t.Context(), id); escaped != nil || !errors.Is(err, platforms.ErrHistoryUnavailable) {
		t.Fatalf("read outside native root: %+v, %v", escaped, err)
	}
	if _, err := os.Stat(outside); errors.Is(err, os.ErrNotExist) {
		t.Fatal("external file was removed")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := unix.Mkfifo(path, 0o600); err != nil {
		t.Fatal(err)
	}
	if snapshot, err := r.HistorySnapshot(t.Context(), id); snapshot != nil || !errors.Is(err, platforms.ErrHistoryUnavailable) {
		t.Fatalf("FIFO transcript snapshot = %+v, %v", snapshot, err)
	}
	if entries, err := r.HistoryInventory(t.Context()); entries != nil || !errors.Is(err, platforms.ErrHistoryUnavailable) {
		t.Fatalf("FIFO transcript inventory = %+v, %v", entries, err)
	}
}
