package db

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

func TestHistoryIncludesHiddenSessionsAndFullPayloads(t *testing.T) {
	d := openTestDB(t)
	defer d.Close()
	insertSession(t, d, "root", "Root", "/repo", 1, 3)
	insertSubagent(t, d, "child", "root", "completed subagent", "/repo", 1, 2)
	insertMessage(t, d, "message", "root", 1, map[string]any{"role": "user", "summary": map[string]any{"diffs": "retained patch"}})
	insertPart(t, d, "part", "message", "root", 1, map[string]any{"type": "text", "text": "hello"})
	entries, err := d.HistoryInventory(t.Context())
	if err != nil || len(entries) != 2 {
		t.Fatalf("complete inventory: %+v %v", entries, err)
	}
	snapshot, err := d.HistorySnapshot(t.Context(), "root")
	if err != nil || len(snapshot.Messages) != 1 || len(snapshot.Parts) != 1 || !strings.Contains(string(snapshot.Messages[0].Data), "retained patch") {
		t.Fatalf("full payload: %+v %v", snapshot, err)
	}
	if _, err := d.HistorySnapshot(t.Context(), "missing"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	if _, err := d.HistorySourceKey(t.Context()); err == nil {
		t.Fatal("accepted memory database source identity")
	}
	path := filepath.Join(t.TempDir(), "source.db")
	if _, err := d.db.Exec(`VACUUM INTO ?`, path); err != nil {
		t.Fatal(err)
	}
	reader, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	canonicalPath, err := filepath.EvalSymlinks(path)
	if err != nil {
		t.Fatal(err)
	}
	if key, err := reader.HistorySourceKey(t.Context()); err != nil || key != canonicalPath {
		t.Fatalf("source key %q %v", key, err)
	}
	if snapshot, err := reader.HistorySnapshot(t.Context(), "child"); err != nil || snapshot.Session.ParentID != "root" {
		t.Fatalf("child: %+v %v", snapshot, err)
	}
}

func TestIsSubagentTitle(t *testing.T) {
	for title, want := range map[string]bool{
		"Explore (@explore subagent)": true,
		"Review (general SUBAGENT)":   true,
		"( subagent)":                 true,
		"Root":                        false,
		"completed subagent":          false,
		"subagent)":                   false,
		"Explore (@explore subagent":  false,
		"":                            false,
	} {
		if got := isSubagentTitle(title); got != want {
			t.Errorf("isSubagentTitle(%q) = %v, want %v", title, got, want)
		}
	}
}

func TestHistoryStorageErrorsAndCancellation(t *testing.T) {
	d := openTestDB(t)
	insertSession(t, d, "root", "Root", "/repo", 1, 2)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := d.HistorySnapshot(ctx, "root"); err == nil {
		t.Fatal("read cancelled snapshot")
	}
	if _, err := d.HistoryInventory(ctx); err == nil {
		t.Fatal("read cancelled inventory")
	}
	if _, err := d.db.Exec("DROP TABLE part"); err != nil {
		t.Fatal(err)
	}
	if _, err := d.HistorySnapshot(t.Context(), "root"); err == nil {
		t.Fatal("returned snapshot with missing parts table")
	}
	if _, err := d.db.Exec("DROP TABLE message"); err != nil {
		t.Fatal(err)
	}
	if _, err := d.HistorySnapshot(t.Context(), "root"); err == nil {
		t.Fatal("returned snapshot with missing message table")
	}
	d.Close()
	if _, err := d.HistoryInventory(t.Context()); err == nil {
		t.Fatal("read closed inventory")
	}
	if _, err := d.HistorySourceKey(t.Context()); err == nil {
		t.Fatal("read closed source identity")
	}
}
