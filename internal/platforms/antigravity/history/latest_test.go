package antigravityhistory_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
)

func writeTranscript(t *testing.T, root, log string) string {
	t.Helper()
	dir := filepath.Join(root, "brain", rootID, ".system_generated", "logs")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "transcript.jsonl")
	if err := os.WriteFile(path, []byte(log), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

const (
	userStep      = `{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-12-08T15:46:28Z","content":"<USER_REQUEST>\nSay OK.\n</USER_REQUEST>"}`
	assistantStep = `{"step_index":1,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-08T15:46:29Z","model":"gemini-test","content":"OK"}`
	toolStep      = `{"step_index":%d,"source":"MODEL","type":"TOOL_CALL","status":"DONE","created_at":"2026-12-08T15:46:30Z","content":%q}`
)

func TestLatestMessageMatchesSnapshot(t *testing.T) {
	root, conn := nativeIndex(t)
	insertSummary(t, conn, "Latest")
	r := openIndex(t, root)
	if msg, err := r.LatestMessage(t.Context(), rootID); msg != nil || err != nil {
		t.Fatalf("missing transcript latest = %+v, %v", msg, err)
	}
	if _, err := r.LatestMessage(t.Context(), "63fabe9b-8151-48fe-bd10-5d7fdcd78d2a"); !errors.Is(err, platforms.ErrNotFound) {
		t.Fatalf("unknown session: %v", err)
	}
	if _, err := r.LatestMessage(t.Context(), "not-a-uuid"); !errors.Is(err, platforms.ErrNotFound) {
		t.Fatalf("invalid session: %v", err)
	}

	// Trailing non-message steps, larger than one read chunk, must be skipped.
	filler := strings.Repeat("x", 100<<10)
	log := userStep + "\n" + assistantStep + "\n" + fmt.Sprintf(toolStep, 2, filler) + "\n" + fmt.Sprintf(toolStep, 3, filler)
	plannerToolStep := `{"step_index":1,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-08T15:46:29Z","model":"gemini-test","tool_calls":[{"name":"read_file","args":{"Path":"\"/a\""}}]}`
	genericStep := `{"step_index":2,"source":"MODEL","type":"GENERIC","status":"DONE","created_at":"2026-12-08T15:46:30Z","content":"ok"}`
	for _, tc := range []struct{ name, log, want, role string }{
		{"assistant behind tool steps", log + "\n", rootID + ":step:1", "assistant"},
		{"assistant tool call behind generic result", userStep + "\n" + plannerToolStep + "\n" + genericStep + "\n", rootID + ":step:1", "assistant"},
		{"no trailing newline", log, rootID + ":step:1", "assistant"},
		{"only user", userStep + "\n", rootID + ":step:0", "user"},
		{"no messages", fmt.Sprintf(toolStep, 0, "x") + "\n", "", ""},
		{"empty", "", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			writeTranscript(t, root, tc.log)
			msg, err := r.LatestMessage(t.Context(), rootID)
			if err != nil {
				t.Fatal(err)
			}
			if tc.want == "" {
				if msg != nil {
					t.Fatalf("latest = %+v", msg)
				}
				return
			}
			snapshot, err := r.HistorySnapshot(t.Context(), rootID)
			if err != nil {
				t.Fatal(err)
			}
			last := snapshot.Messages[len(snapshot.Messages)-1]
			if msg == nil || msg.ID != tc.want || msg.ID != last.ID || msg.SessionID != rootID ||
				msg.TimeCreated != last.TimeCreated || string(msg.Data) != string(last.Data) {
				t.Fatalf("latest = %+v, snapshot last = %+v", msg, last)
			}
			var data db.MessageData
			if err := json.Unmarshal(msg.Data, &data); err != nil || data.Role != tc.role {
				t.Fatalf("latest data = %s, %v", msg.Data, err)
			}
		})
	}
}

func TestLatestMessageRefusesUnreadableTranscripts(t *testing.T) {
	root, conn := nativeIndex(t)
	insertSummary(t, conn, "Latest")
	r := openIndex(t, root)
	for _, tc := range []struct{ name, log string }{
		{"invalid trailing record", userStep + "\n" + `{"step_index":2`},
		{"record without index", userStep + "\n" + `{"type":"USER_INPUT"}` + "\n"},
		{"blank line", userStep + "\n\n" + fmt.Sprintf(toolStep, 2, "x") + "\n"},
		{"unclosed request", strings.Replace(userStep, `\n</USER_REQUEST>`, ``, 1) + "\n"},
		{"oversized record", userStep + "\n" + fmt.Sprintf(toolStep, 2, strings.Repeat("x", 9<<20)) + "\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			writeTranscript(t, root, tc.log)
			if msg, err := r.LatestMessage(t.Context(), rootID); msg != nil || !errors.Is(err, platforms.ErrHistoryUnavailable) {
				t.Fatalf("latest = %+v, %v", msg, err)
			}
		})
	}
	path := writeTranscript(t, root, "")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "outside.jsonl")
	if err := os.WriteFile(outside, []byte(userStep+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, path); err != nil {
		t.Fatal(err)
	}
	if msg, err := r.LatestMessage(t.Context(), rootID); msg != nil || !errors.Is(err, platforms.ErrHistoryUnavailable) {
		t.Fatalf("symlinked latest = %+v, %v", msg, err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := unix.Mkfifo(path, 0o600); err != nil {
		t.Fatal(err)
	}
	if msg, err := r.LatestMessage(t.Context(), rootID); msg != nil || !errors.Is(err, platforms.ErrHistoryUnavailable) {
		t.Fatalf("FIFO latest = %+v, %v", msg, err)
	}
}

func TestPartialSnapshotKeepsCreationTime(t *testing.T) {
	root, conn := nativeIndex(t)
	insertSummary(t, conn, "No transcript yet")
	r := openIndex(t, root)
	snapshot, err := r.HistorySnapshot(t.Context(), rootID)
	want := time.Date(2026, 12, 8, 15, 46, 28, 0, time.UTC).UnixMilli()
	if err != nil || !snapshot.Partial || snapshot.Session.TimeCreated != want {
		t.Fatalf("partial snapshot = %+v, %v", snapshot, err)
	}
	if _, err := conn.Exec(`UPDATE conversation_summaries SET last_user_input_time = '0001-01-01 00:00:00+00:00'`); err != nil {
		t.Fatal(err)
	}
	snapshot, err = r.HistorySnapshot(t.Context(), rootID)
	updated := time.Date(2026, 12, 8, 15, 46, 28, 242751000, time.UTC).UnixMilli()
	if err != nil || snapshot.Session.TimeCreated != updated {
		t.Fatalf("snapshot without user input time = %+v, %v", snapshot, err)
	}
}
