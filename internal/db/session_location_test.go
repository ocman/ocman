package db

import (
	"database/sql"
	"fmt"
	"strings"
	"testing"
)

func TestSessionLocationsMatchIdentitiesWithoutCreationTimes(t *testing.T) {
	path := writeV2DB(t)
	w, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	if _, err := w.Exec(`UPDATE session_v2 SET parent_id='ses_a', directory='/other' WHERE id='ses_b'`); err != nil {
		t.Fatal(err)
	}
	d, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	want, err := d.GetSessionIdentities(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	got, err := d.GetSessionLocations(t.Context())
	if err != nil || len(got) != 2 || len(want) != 2 {
		t.Fatalf("locations %+v, identities %+v: %v", got, want, err)
	}
	for i := range want {
		if want[i].TimeCreated != 1 {
			t.Fatalf("identity without its creation time: %+v", want[i])
		}
		if g := got[i]; g.ID != want[i].ID || g.Directory != want[i].Directory || g.Title != want[i].Title || g.ParentID != want[i].ParentID || g.TimeCreated != 0 {
			t.Fatalf("location %+v, want the fields of %+v without a creation time", g, want[i])
		}
	}
	d.Close()
	if _, err := d.GetSessionLocations(t.Context()); err == nil {
		t.Fatal("a closed database listed sessions")
	}
}

// OpenCode stores large permission values before the creation time. The time must be
// a real timestamp: SQLite keeps 0 and 1 in the row header, before those values.
func BenchmarkSessionReadsWithLargePermissions(b *testing.B) {
	path := b.TempDir() + "/opencode.db"
	w, err := sql.Open("sqlite", path)
	if err != nil {
		b.Fatal(err)
	}
	if _, err := w.Exec(v2SchemaDDL); err != nil {
		b.Fatal(err)
	}
	tx, err := w.Begin()
	if err != nil {
		b.Fatal(err)
	}
	permission := strings.Repeat("x", 88<<10)
	for i := range 3_000 {
		if _, err := tx.Exec(`INSERT INTO session_v2 (id,directory,title,permission,time_created) VALUES (?,?,'title',?,1767312000000)`,
			fmt.Sprintf("ses_%05d", i), fmt.Sprintf("/projects/%d", i), permission); err != nil {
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
	b.Run("identities", func(b *testing.B) {
		for b.Loop() {
			if rows, err := d.GetSessionIdentities(b.Context()); err != nil || len(rows) != 3_000 {
				b.Fatal(len(rows), err)
			}
		}
	})
	b.Run("locations", func(b *testing.B) {
		for b.Loop() {
			if rows, err := d.GetSessionLocations(b.Context()); err != nil || len(rows) != 3_000 {
				b.Fatal(len(rows), err)
			}
		}
	})
}
