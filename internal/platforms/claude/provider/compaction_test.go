package claudeprovider

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Claude writes the compaction summary as a user record flagged
// isCompactSummary. It must convert to the compaction marker shape OpenCode
// uses (an assistant summary message), not a prompt the user typed.
var compactedTranscript = strings.Join([]string{
	`{"type":"user","uuid":"u1","timestamp":"2026-12-15T10:00:01Z","message":{"role":"user","content":"Fix the bug"}}`,
	`{"type":"assistant","uuid":"a1","timestamp":"2026-12-15T10:00:02Z","message":{"id":"msg_A","model":"m","stop_reason":"tool_use","content":[{"type":"tool_use","id":"t1","name":"Bash","input":{"command":"ls"}}]}}`,
	`{"type":"system","subtype":"compact_boundary","uuid":"b1","timestamp":"2026-12-15T10:00:03Z","content":"Conversation compacted"}`,
	`{"type":"user","uuid":"s1","timestamp":"2026-12-15T10:00:04Z","isCompactSummary":true,"isVisibleInTranscriptOnly":true,"message":{"role":"user","content":"This session is being continued from a previous conversation that ran out of context."}}`,
	`{"type":"assistant","uuid":"a2","timestamp":"2026-12-15T10:00:05Z","message":{"id":"msg_B","model":"m","content":[{"type":"text","text":"Continuing."}]}}`,
}, "\n") + "\n"

func TestCompactSummaryConvertsToCompactionMarker(t *testing.T) {
	c := &Converter{SessionID: "session"}
	for _, raw := range strings.Split(strings.TrimSpace(compactedTranscript), "\n") {
		c.Add([]byte(raw))
	}
	c.Finish()
	if len(c.Messages) != 4 {
		t.Fatalf("messages = %d, want prompt, tool call, compaction, reply", len(c.Messages))
	}
	var info map[string]any
	if err := json.Unmarshal(c.Messages[2].Data, &info); err != nil {
		t.Fatal(err)
	}
	if info["id"] != "s1" || info["role"] != "assistant" || info["summary"] != true || info["agent"] != "compaction" || info["finish"] != "stop" {
		t.Fatalf("compaction message = %v", info)
	}
	var part map[string]any
	for _, p := range c.Parts {
		if p.MessageID == "s1" {
			if err := json.Unmarshal(p.Data, &part); err != nil {
				t.Fatal(err)
			}
		}
	}
	if part["type"] != "text" || !strings.HasPrefix(part["text"].(string), "This session is being continued") {
		t.Fatalf("compaction part = %v", part)
	}
}

func TestCompactSummaryIsNotTheSessionPrompt(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ses.jsonl")
	if err := os.WriteFile(path, []byte(compactedTranscript), 0o600); err != nil {
		t.Fatal(err)
	}
	e, err := scanFile(path, filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	if e.Messages != 4 || e.Title != "Fix the bug" {
		t.Fatalf("messages = %d, title = %q", e.Messages, e.Title)
	}
	// Only the summary line: the session is still busy, as after a prompt.
	path = filepath.Join(t.TempDir(), "ses.jsonl")
	lines := strings.Split(compactedTranscript, "\n")
	if err := os.WriteFile(path, []byte(strings.Join(lines[:4], "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if e, err = scanFile(path, filepath.Dir(path)); err != nil {
		t.Fatal(err)
	}
	if e.LatestID != "s1" || e.LatestRole != "assistant" || e.Inferred != string(inferStatus("user", "", false, false)) {
		t.Fatalf("latest = %q/%q, inferred = %q", e.LatestID, e.LatestRole, e.Inferred)
	}
}
