package antigravityhistory

import (
	"database/sql"
	"net/url"
	"os"
	"path/filepath"
	"testing"
)

// Some filesystems update timestamps at a coarser granularity than successive
// SQLite commits, and an in-place update or a WAL restart keeps the file size.
// The cache key must still change, so it cannot depend on file metadata alone.
func TestSummaryKeyDetectsCommitsWithIdenticalFileMetadata(t *testing.T) {
	for _, tc := range []struct {
		name, journal string
		// restart checkpoints the WAL so the next commit rewrites it from the
		// start with new salts instead of growing it.
		restart bool
	}{
		{name: "rollback journal", journal: "DELETE"},
		{name: "WAL restart", journal: "WAL", restart: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			u := url.URL{Scheme: "file", Path: filepath.Join(dir, summaryPath)}
			conn, err := sql.Open("sqlite", u.String())
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			conn.SetMaxOpenConns(1)
			exec := func(stmts ...string) {
				t.Helper()
				for _, stmt := range stmts {
					if _, err := conn.Exec(stmt); err != nil {
						t.Fatal(err)
					}
				}
			}
			exec("PRAGMA journal_mode = "+tc.journal, "PRAGMA wal_autocheckpoint = 0",
				"CREATE TABLE t (v TEXT NOT NULL)", "INSERT INTO t VALUES ('a')", "UPDATE t SET v = 'b'")
			if tc.restart {
				exec("PRAGMA wal_checkpoint(RESTART)")
			}
			root, err := os.OpenRoot(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer root.Close()
			before, err := summaryFingerprints(root)
			if err != nil {
				t.Fatal(err)
			}
			exec("UPDATE t SET v = 'c'")
			after, err := summaryFingerprints(root)
			if err != nil {
				t.Fatal(err)
			}
			for n := range after.files {
				if after.files[n].size != before.files[n].size {
					t.Fatalf("file %d changed size (%d to %d); the test must not rely on growth",
						n, before.files[n].size, after.files[n].size)
				}
				// Simulate a filesystem whose timestamps did not advance.
				after.files[n].mtime, after.files[n].ctime = before.files[n].mtime, before.files[n].ctime
			}
			if after == before {
				t.Fatal("summary key did not change after a commit")
			}
		})
	}
}
