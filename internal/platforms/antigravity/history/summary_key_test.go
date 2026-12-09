package antigravityhistory

import (
	"database/sql"
	"net/url"
	"os"
	"path/filepath"
	"testing"
)

// Some filesystems update timestamps at a coarser granularity than successive
// SQLite commits, and an in-place update keeps the file size. The cache key
// must still change, so it cannot depend on file metadata alone.
func TestSummaryKeyDetectsCommitsWithIdenticalFileMetadata(t *testing.T) {
	for _, journal := range []string{"DELETE", "WAL"} {
		t.Run(journal, func(t *testing.T) {
			dir := t.TempDir()
			u := url.URL{Scheme: "file", Path: filepath.Join(dir, summaryPath)}
			conn, err := sql.Open("sqlite", u.String())
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			conn.SetMaxOpenConns(1)
			for _, stmt := range []string{
				"PRAGMA journal_mode = " + journal,
				"PRAGMA wal_autocheckpoint = 0",
				"CREATE TABLE t (v TEXT NOT NULL)",
				"INSERT INTO t VALUES ('a')",
			} {
				if _, err := conn.Exec(stmt); err != nil {
					t.Fatal(err)
				}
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
			if _, err := conn.Exec("UPDATE t SET v = 'b'"); err != nil {
				t.Fatal(err)
			}
			after, err := summaryFingerprints(root)
			if err != nil {
				t.Fatal(err)
			}
			// Simulate a filesystem whose timestamps did not advance.
			for n := range after.files {
				after.files[n].mtime, after.files[n].ctime = before.files[n].mtime, before.files[n].ctime
			}
			if journal == "DELETE" {
				after.files[0].size = before.files[0].size
			}
			if after == before {
				t.Fatal("summary key did not change after a commit")
			}
		})
	}
}
