package claudeprovider

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ocman/ocman/internal/conversationingest"
	"github.com/ocman/ocman/internal/conversationread"
	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/statev2"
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
	e, _, _, err := scanIndex(path, filepath.Dir(path), nil)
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
	if e, _, _, err = scanIndex(path, filepath.Dir(path), nil); err != nil {
		t.Fatal(err)
	}
	if e.LatestID != "s1" || e.LatestRole != "assistant" || e.Inferred != string(inferStatus("user", "", false, false)) {
		t.Fatalf("latest = %q/%q, inferred = %q", e.LatestID, e.LatestRole, e.Inferred)
	}
}

// History imported before compact summaries were converted holds the summary
// as a user message. The upgrade must re-read every Claude session in full:
// the source version changes, and a pre-upgrade cursor must not resume after
// the stale row.
func TestCompactSummaryUpgradeReconvertsImportedHistory(t *testing.T) {
	const id = "33333333-3333-4333-8333-333333333333"
	idx := openSynced(t, transcriptConfig(t, id, compactedTranscript))
	reader := &HistoryReader{index: idx}
	e, err := idx.get(t.Context(), id)
	if err != nil || e == nil {
		t.Fatalf("entry: %+v %v", e, err)
	}
	legacyVersion := fmt.Sprintf("%d:%d", e.Mtime, e.Size)
	inventory, err := reader.Inventory(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range inventory {
		if entry.ID == id && entry.Version == legacyVersion {
			t.Fatal("source version is unchanged, so imported history is never re-read")
		}
	}
	first, cursor, err := reader.Delta(t.Context(), id, "")
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]any
	if err := json.Unmarshal([]byte(cursor), &fields); err != nil {
		t.Fatal(err)
	}
	delete(fields, "Projection")
	legacyCursor, _ := json.Marshal(fields)

	// The canonical store holds the pre-upgrade shape: the summary as a prompt.
	store, err := statev2.Open(filepath.Join(t.TempDir(), "history.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.RegisterInstance(t.Context(), statev2.Instance{ID: "claude", OwnerID: "owner", Platform: "claudecode", SourceKey: "fixture"}); err != nil {
		t.Fatal(err)
	}
	key := statev2.Key{InstanceID: "claude", SessionID: id}
	legacy := *first
	legacy.Messages = append([]db.Message{}, first.Messages...)
	for i, m := range legacy.Messages {
		if m.ID == "s1" {
			legacy.Messages[i].Data = []byte(`{"id":"s1","sessionID":"` + id + `","role":"user","time":{"created":` + fmt.Sprint(m.TimeCreated) + `}}`)
		}
	}
	revision := int64(0)
	commit := func(snapshot *db.HistorySnapshot) {
		t.Helper()
		batch, _, err := conversationingest.Normalize(key, snapshot)
		if err != nil {
			t.Fatal(err)
		}
		batch.ExpectedRevision = revision
		result, err := store.Commit(t.Context(), batch)
		if err != nil {
			t.Fatal(err)
		}
		revision = result.Revision
	}
	commit(&legacy)

	appendTranscript(t, idx, id, `{"type":"assistant","uuid":"a3","timestamp":"2026-12-15T10:00:06Z","message":{"id":"msg_C","model":"m","content":[{"type":"text","text":"Done."}]}}`)
	after, _, err := reader.Delta(t.Context(), id, string(legacyCursor))
	if err != nil {
		t.Fatal(err)
	}
	if after.Partial || after.MessageOffset != 0 {
		t.Fatalf("pre-upgrade cursor resumed after the stale summary: partial=%v offset=%d", after.Partial, after.MessageOffset)
	}
	commit(after)
	page, err := store.ReadConversation(t.Context(), key, 30, 0)
	if err != nil {
		t.Fatal(err)
	}
	detail, err := conversationread.Convert(page, &platforms.ConversationHead{}, "claudecode")
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range detail.Messages {
		if m.ID != "s1" {
			continue
		}
		var info map[string]any
		if err := json.Unmarshal(m.Data, &info); err != nil {
			t.Fatal(err)
		}
		if info["role"] != "assistant" || info["agent"] != "compaction" {
			t.Fatalf("canonical summary after upgrade = %v", info)
		}
		return
	}
	t.Fatal("summary missing from the canonical conversation")
}

// transcriptConfig writes one old transcript into a fresh Claude config dir.
func transcriptConfig(t *testing.T, id, transcript string) string {
	t.Helper()
	config := t.TempDir()
	path := filepath.Join(config, "projects", "-work-repo", id+".jsonl")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(transcript), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, past, past); err != nil {
		t.Fatal(err)
	}
	return config
}

// A transcript whose first text is the summary has no prompt title.
func TestCompactSummaryIsNeverTheTitle(t *testing.T) {
	const id = "44444444-4444-4444-8444-444444444444"
	lines := strings.Split(strings.TrimSpace(compactedTranscript), "\n")
	idx := openSynced(t, transcriptConfig(t, id, strings.Join(lines[2:], "\n")+"\n"))
	e, err := idx.get(t.Context(), id)
	if err != nil || e == nil {
		t.Fatalf("entry: %+v %v", e, err)
	}
	if e.Title != "" || e.Messages != 2 {
		t.Fatalf("title = %q, messages = %d", e.Title, e.Messages)
	}
}

// The index resumes appended transcripts from a saved cursor; the summary and
// the reply after it must classify as in a full scan.
func TestCompactSummaryIndexAppendMatchesFullScan(t *testing.T) {
	const id = "55555555-5555-4555-8555-555555555555"
	lines := strings.Split(strings.TrimSpace(compactedTranscript), "\n")
	idx := openSynced(t, transcriptConfig(t, id, strings.Join(lines[:3], "\n")+"\n"))
	for _, want := range []struct {
		line         string
		messages     int
		latest, role string
	}{{lines[3], 3, "s1", "assistant"}, {lines[4], 4, "msg_B", "assistant"}} {
		appendTranscript(t, idx, id, want.line)
		e, err := idx.get(t.Context(), id)
		if err != nil || e == nil {
			t.Fatalf("entry: %+v %v", e, err)
		}
		if e.Messages != want.messages || e.LatestID != want.latest || e.LatestRole != want.role || e.Title != "Fix the bug" {
			t.Fatalf("after %s: messages = %d, latest = %q/%q, title = %q", want.latest, e.Messages, e.LatestID, e.LatestRole, e.Title)
		}
		if want.latest == "s1" && e.Inferred != string(inferStatus("user", "", false, false)) {
			t.Fatalf("inferred after summary = %q", e.Inferred)
		}
	}
}

func TestUserTypedContinuationPrefixRemainsUserMessage(t *testing.T) {
	c := &Converter{SessionID: "session"}
	c.Add([]byte(`{"type":"user","uuid":"u1","timestamp":"2026-12-15T10:00:01Z","message":{"role":"user","content":"This session is being continued from a previous conversation — please check why."}}`))
	c.Finish()
	if len(c.Messages) != 1 {
		t.Fatalf("messages = %d, want 1", len(c.Messages))
	}
	var info map[string]any
	if err := json.Unmarshal(c.Messages[0].Data, &info); err != nil {
		t.Fatal(err)
	}
	if info["role"] != "user" || info["summary"] != nil || info["agent"] != nil {
		t.Fatalf("user prompt misclassified: %v", info)
	}
}
