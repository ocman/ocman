package app

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/ocman/ocman/internal/db"
)

func TestOpenOpenCodeDB_MissingFileIsNotFatal(t *testing.T) {
	database, issue, err := openOpenCodeDB(filepath.Join(t.TempDir(), "opencode.db"))
	if err != nil || database != nil {
		t.Fatalf("want nil db and nil error, got db=%v err=%v", database, err)
	}
	if issue == nil || issue.ID != "opencode-db-missing" {
		t.Fatalf("want opencode-db-missing issue, got %+v", issue)
	}
}

func TestOpenOpenCodeDB_EmptyFileDisablesOpenCode(t *testing.T) {
	path := filepath.Join(t.TempDir(), "opencode.db")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	database, issue, err := openOpenCodeDB(path)
	if database != nil {
		database.Close()
	}
	if err != nil || database != nil || issue == nil || issue.ID != "opencode-db-missing" {
		t.Fatalf("empty database must leave OpenCode unavailable: db=%v issue=%+v err=%v", database, issue, err)
	}
}

func TestOpenOpenCodeDB_EmptySQLiteDisablesOpenCode(t *testing.T) {
	path := filepath.Join(t.TempDir(), "opencode.db")
	writable, err := db.OpenReadWrite(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := writable.Close(); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(path); err != nil || info.Size() == 0 {
		t.Fatalf("expected a SQLite file with an empty schema: info=%v err=%v", info, err)
	}
	database, issue, err := openOpenCodeDB(path)
	if database != nil {
		database.Close()
	}
	if err != nil || database != nil || issue == nil || issue.ID != "opencode-db-missing" {
		t.Fatalf("empty SQLite database must leave OpenCode unavailable: db=%v issue=%+v err=%v", database, issue, err)
	}
}

func TestOpenOpenCodeDB_UnreadableIsFatal(t *testing.T) {
	// A directory exists but is not a database: the error must surface.
	database, issue, err := openOpenCodeDB(t.TempDir())
	if database != nil {
		database.Close()
	}
	if err == nil || issue != nil {
		t.Fatalf("want error and no issue, got issue=%+v err=%v", issue, err)
	}
}
