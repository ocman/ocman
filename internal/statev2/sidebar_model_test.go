package statev2

import (
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"testing"
)

func sidebarModel(t *testing.T, d *DB, key Key) string {
	t.Helper()
	var model string
	err := d.db.QueryRow(`SELECT last_model FROM session_sidebar_model WHERE instance_id=? AND session_id=?`, key.InstanceID, key.SessionID).Scan(&model)
	if errors.Is(err, sql.ErrNoRows) {
		return ""
	}
	if err != nil {
		t.Fatal(err)
	}
	return model
}

func TestSidebarModelTracksLatestAssistantModel(t *testing.T) {
	path := filepath.Join(t.TempDir(), "history.db")
	d, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	register(t, d, "first")
	b := fixture("first")
	b.Messages = []Message{
		{ID: "a1", Position: 0, Role: "assistant", Provider: "anthropic", Model: "anthropic/claude-old", CreatedAt: 11, ConversationVisible: true},
		{ID: "u1", Position: 1, Role: "user", Provider: "openai", Model: "openai/gpt-user", CreatedAt: 12, ConversationVisible: true},
	}
	b.Parts = nil
	r := commit(t, d, b)
	if got := sidebarModel(t, d, b.Session.Key); got != "anthropic/claude-old" {
		t.Fatalf("model after first turn = %q", got)
	}

	b.Messages = append(b.Messages, Message{ID: "a2", Position: 2, Role: "assistant", Model: "bare-model", CreatedAt: 13, ConversationVisible: true})
	b.ExpectedRevision = r.Revision
	b.Checkpoint = &CheckpointUpdate{Stream: "runtime/generation", ExpectedCursor: "1", Cursor: "2"}
	commit(t, d, b)
	if got := sidebarModel(t, d, b.Session.Key); got != "bare-model" {
		t.Fatalf("model after second turn = %q", got)
	}
	page, err := d.ReadConversation(t.Context(), b.Session.Key, 1, 0)
	if err != nil || page.Conversation.LastModel != "bare-model" {
		t.Fatalf("conversation last model = %q, %v", page.Conversation.LastModel, err)
	}

	empty := fixture("first")
	empty.Session.SessionID = "no-model"
	empty.Messages = []Message{{ID: "u", Role: "user", Model: "ignored", CreatedAt: 11, ConversationVisible: true}}
	empty.Parts = nil
	empty.Checkpoint = nil
	commit(t, d, empty)
	if got := sidebarModel(t, d, empty.Session.Key); got != "" {
		t.Fatalf("session without assistant model = %q", got)
	}

	// Upgrading backfills retained history.
	if _, err := d.db.Exec(`DROP TABLE session_sidebar_model; ` + dropSessionMessages + `PRAGMA user_version=` + fmt.Sprint(migrationIndex(t, sidebarModelSchema))); err != nil {
		t.Fatal(err)
	}
	d.Close()
	if d, err = Open(path); err != nil {
		t.Fatal(err)
	}
	if got := sidebarModel(t, d, b.Session.Key); got != "bare-model" {
		t.Fatalf("backfilled model = %q", got)
	}
	if got := sidebarModel(t, d, empty.Session.Key); got != "" {
		t.Fatalf("backfilled session without assistant model = %q", got)
	}
}
