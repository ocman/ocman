package antigravityhistory_test

import (
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/ocman/ocman/internal/db"
	antigravityhistory "github.com/ocman/ocman/internal/platforms/antigravity/history"
)

func summaryCopies(t *testing.T, tmp string) []string {
	t.Helper()
	copies, err := filepath.Glob(filepath.Join(tmp, "ocman-antigravity-index-*"))
	if err != nil {
		t.Fatal(err)
	}
	return copies
}

func TestSummaryCopyIsReusedUntilSourceChanges(t *testing.T) {
	for _, wal := range []bool{false, true} {
		t.Run(map[bool]string{false: "rollback", true: "WAL"}[wal], func(t *testing.T) {
			tmp := t.TempDir()
			t.Setenv("TMPDIR", tmp)
			root, conn := nativeIndex(t)
			if wal {
				if _, err := conn.Exec(`PRAGMA journal_mode = WAL`); err != nil {
					t.Fatal(err)
				}
			}
			insertSummary(t, conn, "First")
			r, err := antigravityhistory.NewIndex(root)
			if err != nil {
				t.Fatal(err)
			}
			title := func() string {
				t.Helper()
				metadata, err := r.SessionIdentityMetadata(t.Context(), rootID)
				if err != nil {
					t.Fatal(err)
				}
				return metadata.Title
			}
			if got := title(); got != "First" {
				t.Fatalf("title = %q", got)
			}
			first := summaryCopies(t, tmp)
			for range 3 {
				if _, err := r.HistorySnapshot(t.Context(), rootID); err != nil {
					t.Fatal(err)
				}
				if _, err := r.HistoryInventory(t.Context()); err != nil {
					t.Fatal(err)
				}
			}
			if got := summaryCopies(t, tmp); len(first) != 1 || len(got) != 1 || got[0] != first[0] {
				t.Fatalf("summary copies = %v, then %v; want one reused copy", first, got)
			}
			if _, err := conn.Exec(`UPDATE conversation_summaries SET title = 'Second'`); err != nil {
				t.Fatal(err)
			}
			if got := title(); got != "Second" {
				t.Fatalf("title after source change = %q", got)
			}
			if got := summaryCopies(t, tmp); len(got) != 1 || got[0] == first[0] {
				t.Fatalf("summary copies after change = %v, previous %v", got, first)
			}
			if err := r.Close(); err != nil {
				t.Fatal(err)
			}
			if got := summaryCopies(t, tmp); len(got) != 0 {
				t.Fatalf("summary copies after Close = %v", got)
			}
			if got := title(); got != "Second" {
				t.Fatalf("title after Close = %q", got)
			}
			if err := r.Close(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestSummaryCopyIsSafeForConcurrentReadersAndWriters(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	root, conn := nativeIndex(t)
	if _, err := conn.Exec(`PRAGMA journal_mode = WAL`); err != nil {
		t.Fatal(err)
	}
	insertSummary(t, conn, "0")
	r, err := antigravityhistory.NewIndex(root)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	errs := make(chan error, 64)
	for range 8 {
		wg.Go(func() {
			for range 20 {
				_, err := r.SessionIdentityMetadata(t.Context(), rootID)
				if err != nil && !errors.Is(err, db.ErrHistoryChanged) {
					errs <- err
					return
				}
			}
		})
	}
	for n := range 20 {
		if _, err := conn.Exec(`UPDATE conversation_summaries SET title = ?`, n); err != nil {
			t.Fatal(err)
		}
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	if got := summaryCopies(t, tmp); len(got) != 0 {
		t.Fatalf("summary copies after Close = %v", got)
	}
	if _, err := os.Stat(root); err != nil {
		t.Fatal(err)
	}
}
