package state

import "testing"

// Rows queued before the column existed must never look agent-queued.
func TestQueueProvenanceMigrationAndReads(t *testing.T) {
	d := openTestStateDB(t)
	if _, err := d.SQL().Exec(`ALTER TABLE queued_message DROP COLUMN queued_by`); err != nil {
		t.Fatal(err)
	}
	if _, err := d.SQL().Exec(`INSERT INTO queued_message(id,platform,session_id,position,created_at) VALUES ('legacy','opencode','s',1,1)`); err != nil {
		t.Fatal(err)
	}
	tx, err := d.SQL().Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := migrateQueueProvenance(tx); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := d.EnqueueMessage(t.Context(), QueuedMessage{ID: "agent", Platform: "opencode", SessionID: "s", Text: "go", QueuedBy: QueuedByAgentSession("ocm_1")}); err != nil {
		t.Fatal(err)
	}
	head, err := d.HeadQueuedMessage(t.Context(), "opencode", "s")
	if err != nil || head == nil || head.ID != "legacy" || IsAgentQueued(head.QueuedBy) {
		t.Fatalf("legacy head = %+v, %v", head, err)
	}

	// A platform switch re-keys the queue and must keep who queued each row.
	tx, err = d.SQL().Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := MoveQueuedMessagesTx(t.Context(), tx, Key{Platform: "opencode", SessionID: "s"}, Key{Platform: "codex", SessionID: "s2"}, nil); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	rows, err := d.ListQueuedMessages(t.Context(), "codex", "s2")
	if err != nil || len(rows) != 2 || rows[0].QueuedBy != "" || rows[1].QueuedBy != "mcp:ocm_1" || !IsAgentQueued(rows[1].QueuedBy) {
		t.Fatalf("moved rows = %+v, %v", rows, err)
	}
}
