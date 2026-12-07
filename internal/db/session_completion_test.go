package db

import (
	"database/sql"
	"testing"
)

func TestV2SyntheticMessageDoesNotAdvanceUserPromptTimestamp(t *testing.T) {
	path := writeV2DB(t)
	w, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = w.Exec(`INSERT INTO session_message VALUES
		('msg_synthetic', 'ses_a', 'synthetic', 3, 100, 100,
		'{"text":"automatic follow-up","time":{"created":100}}')`)
	if err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	d, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	row, err := summaryRow(t, d, t.Context(), "ses_a"), error(nil)
	if err != nil {
		t.Fatal(err)
	}
	if row.LastUserPromptAt != 1 {
		t.Fatalf("last user prompt = %d, want 1 before synthetic message", row.LastUserPromptAt)
	}
}

func TestSessionMetadataLookupDoesNotParseMessages(t *testing.T) {
	d := openTestDB(t)
	defer d.Close()
	insertSession(t, d, "metadata", "Metadata", "/repo", 1, 999)
	if _, err := d.db.Exec(`INSERT INTO message (id, session_id, data) VALUES ('invalid', 'metadata', 'not-json')`); err != nil {
		t.Fatal(err)
	}
	row, err := d.GetSession(t.Context(), "metadata")
	if err != nil {
		t.Fatalf("metadata lookup inspected message JSON: %v", err)
	}
	if row.ID != "metadata" || row.Directory != "/repo" || row.TimeUpdated != 999 {
		t.Fatalf("metadata lookup = %+v", row)
	}
}
