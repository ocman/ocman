package statev2

import (
	"path/filepath"
	"testing"
)

func TestAttentionTerminalMigrationRepairsExistingTimestamps(t *testing.T) {
	path := filepath.Join(t.TempDir(), "history.db")
	d, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	register(t, d, "first")
	b := fixture("first")
	b.Parts = nil
	b.Messages = []Message{
		{ID: "prompt", Role: "user", CreatedAt: 100, ConversationVisible: true},
		{ID: "terminal", Role: "assistant", CreatedAt: 110, CompletedAt: 120, Finish: "stop", ConversationVisible: true, Position: 1},
		{ID: "step", Role: "assistant", CreatedAt: 250, CompletedAt: 300, Finish: "tool-calls", ConversationVisible: true, Position: 2},
	}
	commit(t, d, b)
	// Emulate the shipped v17 projection without modifying retained messages.
	if _, err := d.db.Exec(`UPDATE sidebar_attention SET last_turn_completed_at=300; ` + dropSessionMessages + `PRAGMA user_version=17`); err != nil {
		t.Fatal(err)
	}
	if err := d.Close(); err != nil {
		t.Fatal(err)
	}
	d, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	assertAttention(t, d, 120, 100)
	if got := read(t, d, b.Session.Key); got.TotalMessages != 3 || got.Session.Revision != 1 {
		t.Fatalf("migration changed retained history: %+v", got)
	}
	if cursor, err := d.Checkpoint(t.Context(), "first", "runtime/generation"); err != nil || cursor != "1" {
		t.Fatalf("migration changed checkpoint: %q %v", cursor, err)
	}
}

func assertAttention(t *testing.T, d *DB, completed, prompt int64) {
	t.Helper()
	var gotCompleted, gotPrompt int64
	if err := d.db.QueryRow(`SELECT last_turn_completed_at,last_user_prompt_at FROM sidebar_attention`).Scan(&gotCompleted, &gotPrompt); err != nil || gotCompleted != completed || gotPrompt != prompt {
		t.Fatalf("attention=%d/%d want=%d/%d: %v", gotCompleted, gotPrompt, completed, prompt, err)
	}
}
