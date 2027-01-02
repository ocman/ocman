package db

import (
	"database/sql"
	"fmt"
	"slices"
	"strings"
	"testing"
)

func TestStatusCandidateDirectories(t *testing.T) {
	path := writeV2DB(t)
	w, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	const since = int64(1767312000000)
	for i, s := range []struct {
		directory, finish string
		updated           int64
	}{
		{"/src/.worktrees/repo/recent", "stop", since},
		{"/src/.worktrees/repo/recent", "stop", since + 1},
		{"/src/.worktrees/repo/old", "stop", since - 1},
		{"/src/.worktrees/repo/old-tool-calls", "tool-calls", since - 1},
		{"/src/.worktrees/repo/old-unknown", "unknown", since - 1},
		{"/src/repo", "tool-calls", since + 1},
	} {
		id := fmt.Sprintf("ses_c%d", i)
		if _, err := w.Exec(`INSERT INTO session_v2 (id,directory,time_created,time_updated) VALUES (?,?,1,?)`, id, s.directory, s.updated); err != nil {
			t.Fatal(err)
		}
		if _, err := w.Exec(`INSERT INTO session_message VALUES (?,?,'assistant',0,1,1,?)`, "msg_"+id, id,
			fmt.Sprintf(`{"time":{"created":1,"completed":1},"finish":%q,"content":[]}`, s.finish)); err != nil {
			t.Fatal(err)
		}
	}
	d, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	got, err := d.StatusCandidateDirectories(t.Context(), since)
	slices.Sort(got)
	// The project root is not listed: it is read whatever this returns.
	want := []string{"/src/.worktrees/repo/old-tool-calls", "/src/.worktrees/repo/old-unknown", "/src/.worktrees/repo/recent"}
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("candidates = %v, %v, want %v", got, err, want)
	}
}

// Like the measured database, a tenth of the sessions run in worktrees and the
// large permission values belong to the others.
func BenchmarkStatusCandidateDirectoriesWithLargePermissions(b *testing.B) {
	path := b.TempDir() + "/opencode.db"
	w, err := sql.Open("sqlite", path)
	if err != nil {
		b.Fatal(err)
	}
	if _, err := w.Exec(v2SchemaDDL + `CREATE INDEX message_idx ON session_message (session_id, time_created, id)`); err != nil {
		b.Fatal(err)
	}
	tx, err := w.Begin()
	if err != nil {
		b.Fatal(err)
	}
	const since = int64(1767312000000)
	large := strings.Repeat("x", 88<<10)
	for i := range 3_000 {
		directory, permission, updated := fmt.Sprintf("/src/%d", i), large, since-1
		if i%10 == 0 {
			directory, permission = fmt.Sprintf("/src/.worktrees/repo/%d", i), "[]"
		}
		if i%100 == 0 {
			updated = since
		}
		if _, err := tx.Exec(`INSERT INTO session_v2 (id,directory,permission,time_created,time_updated) VALUES (?,?,?,?,?)`,
			fmt.Sprintf("ses_%05d", i), directory, permission, updated, updated); err != nil {
			b.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		b.Fatal(err)
	}
	if err := w.Close(); err != nil {
		b.Fatal(err)
	}
	d, err := Open(path)
	if err != nil {
		b.Fatal(err)
	}
	defer d.Close()
	for b.Loop() {
		if rows, err := d.StatusCandidateDirectories(b.Context(), since); err != nil || len(rows) != 30 {
			b.Fatal(len(rows), err)
		}
	}
}
