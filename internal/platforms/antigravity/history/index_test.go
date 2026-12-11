package antigravityhistory_test

import (
	"database/sql"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	antigravityhistory "github.com/ocman/ocman/internal/platforms/antigravity/history"
)

func nativeIndex(t *testing.T) (string, *sql.DB) {
	t.Helper()
	root := filepath.Join(t.TempDir(), "native # store")
	return root, createNativeIndex(t, root)
}

func createNativeIndex(t *testing.T, root string) *sql.DB {
	t.Helper()
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	path := url.URL{Scheme: "file", Path: filepath.Join(root, "conversation_summaries.db")}
	db, err := sql.Open("sqlite", path.String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	// Columns read from the Antigravity CLI 1.5.25 summary index.
	if _, err := db.Exec(`CREATE TABLE conversation_summaries (
		conversation_id TEXT PRIMARY KEY, title TEXT NOT NULL, preview TEXT NOT NULL,
		last_modified_time DATETIME NOT NULL, workspace_uris TEXT NOT NULL,
		parent_conversation_id TEXT NOT NULL, last_user_input_time DATETIME NOT NULL
	)`); err != nil {
		t.Fatal(err)
	}
	return db
}

func openIndex(t *testing.T, root string) *antigravityhistory.Index {
	t.Helper()
	r, err := antigravityhistory.NewIndex(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close() })
	return r
}

const rootID = "bc587aa5-f234-4b1e-9d04-3a1f8c2b9e41"

func insertSummary(t *testing.T, conn *sql.DB, title string) {
	t.Helper()
	if _, err := conn.Exec(`INSERT INTO conversation_summaries VALUES
		(?, ?, '', '2026-12-08 15:46:28.242751+00:00', '["file:///workspace"]', '', '2026-12-08 15:46:28+00:00')`, rootID, title); err != nil {
		t.Fatal(err)
	}
}

func TestDiscoversNativeConversations(t *testing.T) {
	root, conn := nativeIndex(t)
	const childID = "63fabe9b-8151-48fe-bd10-5d7fdcd78d2a"
	if _, err := conn.Exec(`INSERT INTO conversation_summaries VALUES
		(?, 'Terminal session', '', '2026-12-08 15:46:28.242751+00:00', '["file:///workspace/my%20project","file:///extra"]', '', '2026-12-08 15:45:00+00:00'),
		(?, '', 'Child preview', '2026-12-08 15:47:29+00:00', '["file:///workspace/my%20project"]', ?, '0001-01-01 00:00:00+00:00')`, rootID, childID, rootID); err != nil {
		t.Fatal(err)
	}
	r := openIndex(t, root)
	identity, err := r.HistoryIdentity(t.Context())
	if err != nil || identity.Platform != "antigravity" || filepath.Base(identity.SourceKey) != "native # store" {
		t.Fatalf("identity = %+v, %v", identity, err)
	}
	entries, err := r.HistoryInventory(t.Context())
	if err != nil || len(entries) != 2 || entries[0].ID != childID || entries[1].ID != rootID || entries[1].Version == "" {
		t.Fatalf("inventory = %+v, %v", entries, err)
	}
	metadata, err := r.SessionIdentityMetadata(t.Context(), childID)
	if err != nil || metadata.ID != childID || metadata.Title != "Child preview" || metadata.ParentID != rootID || metadata.Directory != "/workspace/my project" || metadata.TimeUpdated != time.Date(2026, 12, 8, 15, 47, 29, 0, time.UTC).UnixMilli() {
		t.Fatalf("metadata = %+v, %v", metadata, err)
	}
	if _, err := r.SessionIdentityMetadata(t.Context(), "missing"); !errors.Is(err, platforms.ErrNotFound) {
		t.Fatalf("missing session: %v", err)
	}
}

func TestEmptyWorkspaceURIListReturnsEmptyDirectory(t *testing.T) {
	root, conn := nativeIndex(t)
	if _, err := conn.Exec(`INSERT INTO conversation_summaries VALUES
		(?, 'No workspace', '', '2026-12-08 15:46:28+00:00', '', '', '2026-12-08 15:46:28+00:00')`, rootID); err != nil {
		t.Fatal(err)
	}
	r := openIndex(t, root)
	metadata, err := r.SessionIdentityMetadata(t.Context(), rootID)
	if err != nil || metadata.Directory != "" || metadata.Title != "No workspace" {
		t.Fatalf("metadata = %+v, %v", metadata, err)
	}
}

func TestIndexBecomesAvailableWhenStoreIsCreated(t *testing.T) {
	root := filepath.Join(t.TempDir(), ".gemini", "antigravity-cli")
	r := openIndex(t, root)
	before, err := r.HistoryIdentity(t.Context())
	if err != nil || r.Available() {
		t.Fatalf("before store creation: identity = %+v, %v; available = %v", before, err, r.Available())
	}
	if entries, err := r.HistoryInventory(t.Context()); !errors.Is(err, platforms.ErrHistoryUnavailable) || entries != nil {
		t.Fatalf("missing store inventory = %+v, %v", entries, err)
	}
	if _, err := os.Stat(filepath.Dir(root)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("opening history created the store's parent: %v", err)
	}
	conn := createNativeIndex(t, root)
	insertSummary(t, conn, "Created later")
	entries, err := r.HistoryInventory(t.Context())
	if err != nil || !r.Available() || len(entries) != 1 || entries[0].ID != rootID {
		t.Fatalf("created store inventory = %+v, %v; available = %v", entries, err, r.Available())
	}
	after, err := r.HistoryIdentity(t.Context())
	if err != nil || after != before {
		t.Fatalf("identity changed: %+v -> %+v, %v", before, after, err)
	}
}

func TestSummaryIndexReadsCommittedWAL(t *testing.T) {
	root, conn := nativeIndex(t)
	var mode string
	if err := conn.QueryRow(`PRAGMA journal_mode = WAL`).Scan(&mode); err != nil || mode != "wal" {
		t.Fatalf("setting WAL journal mode: %q, %v", mode, err)
	}
	insertSummary(t, conn, "Committed in WAL")
	r := openIndex(t, root)
	entries, err := r.HistoryInventory(t.Context())
	if err != nil || len(entries) != 1 || entries[0].ID != rootID {
		t.Fatalf("WAL inventory = %+v, %v", entries, err)
	}
	snapshot, err := r.HistorySnapshot(t.Context(), rootID)
	if err != nil || snapshot.Session.Title != "Committed in WAL" || snapshot.Version != entries[0].Version {
		t.Fatalf("WAL snapshot = %+v, %v", snapshot, err)
	}
}

func TestSummaryIndexDoesNotReadUncommittedRollbackTransaction(t *testing.T) {
	root, conn := nativeIndex(t)
	insertSummary(t, conn, "Committed title")
	r := openIndex(t, root)
	tx, err := conn.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`UPDATE conversation_summaries SET title = 'Uncommitted title'`); err != nil {
		t.Fatal(err)
	}
	if snap, err := r.HistorySnapshot(t.Context(), rootID); snap != nil || !errors.Is(err, db.ErrHistoryChanged) {
		t.Fatalf("snapshot while a rollback journal exists = %+v, %v", snap, err)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	if snap, err := r.HistorySnapshot(t.Context(), rootID); err != nil || snap.Session.Title != "Committed title" {
		t.Fatalf("snapshot after rollback = %+v, %v", snap, err)
	}
}

func TestRefusesUnsafeSummaryFiles(t *testing.T) {
	outside, conn := nativeIndex(t)
	insertSummary(t, conn, "Outside root")
	const name = "conversation_summaries.db"
	for _, kind := range []string{"symlink", "FIFO", "WAL symlink", "root later symlinked"} {
		t.Run(kind, func(t *testing.T) {
			root := filepath.Join(t.TempDir(), "root")
			r := openIndex(t, root)
			var err error
			if kind == "root later symlinked" {
				err = os.Symlink(outside, root)
			} else {
				if err := os.Mkdir(root, 0o700); err != nil {
					t.Fatal(err)
				}
				path := filepath.Join(root, name)
				switch kind {
				case "symlink":
					err = os.Symlink(filepath.Join(outside, name), path)
				case "FIFO":
					err = unix.Mkfifo(path, 0o600)
				case "WAL symlink":
					createNativeIndex(t, root)
					err = os.Symlink(filepath.Join(outside, name), path+"-wal")
				}
			}
			if err != nil {
				t.Fatal(err)
			}
			if entries, err := r.HistoryInventory(t.Context()); entries != nil || !errors.Is(err, platforms.ErrHistoryUnavailable) {
				t.Fatalf("unsafe summary inventory = %+v, %v", entries, err)
			}
		})
	}
}

func TestUnavailableIndexDoesNotBecomeEmptyInventory(t *testing.T) {
	root := t.TempDir()
	r := openIndex(t, root)
	if entries, err := r.HistoryInventory(t.Context()); !errors.Is(err, platforms.ErrHistoryUnavailable) || entries != nil {
		t.Fatalf("inventory = %+v, %v", entries, err)
	}
	if _, err := os.Stat(filepath.Join(root, "conversation_summaries.db")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("read created native index: %v", err)
	}
}
