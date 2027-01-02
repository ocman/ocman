package sessioncatalog

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/testutil"
)

func mirroredRow(n int) Session {
	return Session{ID: fmt.Sprintf("ocm_%08d-2222-4222-8222-222222222222", n), OwnerID: "box", Platform: "opencode", SourceKey: "src", Origin: User, CreationState: Ready, CreatedAt: 1, UpdatedAt: 2}
}

// A batch answers each ID as GetCanonical does, from either table and in every
// creation state.
func TestGetCanonicalManyMatchesGetCanonical(t *testing.T) {
	s, db := openStore(t)
	source := catalogSource()
	if _, err := s.Reconcile(t.Context(), source, []NativeSession{{ID: "one", Directory: "/repo"}, {ID: "two", Directory: "/repo"}}); err != nil {
		t.Fatal(err)
	}
	ids := []string{"", "missing", mirroredRow(9).ID}
	for _, native := range []string{"one", "two"} {
		row, err := s.FindBinding(t.Context(), Binding{OwnerID: source.OwnerID, Platform: source.Platform, SourceKey: source.SourceKey, NativeID: native})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, row.ID)
	}
	unfinished, _, err := s.Reserve(t.Context(), reservation())
	if err != nil {
		t.Fatal(err)
	}
	ids = append(ids, unfinished.ID, unfinished.ID)
	if err := s.MirrorCanonical(t.Context(), mirroredRow(1)); err != nil {
		t.Fatal(err)
	}
	ids = append(ids, mirroredRow(1).ID)
	// Remote metadata wins over a catalogue row with the same ID.
	if _, err := db.SQL().Exec(`INSERT INTO session_remote_metadata SELECT ?,owner_id,platform,source_key,parent_id,origin,origin_id,purged,created_at,updated_at FROM session_remote_metadata`, ids[3]); err != nil {
		t.Fatal(err)
	}

	got, err := s.GetCanonicalMany(t.Context(), ids)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]Session{}
	for _, id := range ids {
		row, err := s.GetCanonical(t.Context(), id)
		if errors.Is(err, ErrNotFound) {
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		want[id] = row
	}
	if len(want) != 4 || !reflect.DeepEqual(got, want) {
		t.Fatalf("batch = %+v\nsingle = %+v", got, want)
	}
	if got, err := s.GetCanonicalMany(t.Context(), nil); err != nil || len(got) != 0 {
		t.Fatalf("empty batch: %v %v", got, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	for _, ids := range [][]string{nil, ids} {
		if _, err := s.GetCanonicalMany(ctx, ids); !errors.Is(err, context.Canceled) {
			t.Fatalf("cancelled batch: %v", err)
		}
	}
	// An unreadable table is an error, not a missing session.
	for _, table := range []string{"session_catalog", "session_remote_metadata"} {
		if _, err := db.SQL().Exec(`ALTER TABLE ` + table + ` RENAME TO ` + table + `_gone`); err != nil {
			t.Fatal(err)
		}
		if _, err := s.GetCanonicalMany(t.Context(), ids); err == nil || !strings.Contains(err.Error(), "no such table: "+table) {
			t.Fatalf("%s unreadable, but the batch returned %v", table, err)
		}
		if _, err := db.SQL().Exec(`ALTER TABLE ` + table + `_gone RENAME TO ` + table); err != nil {
			t.Fatal(err)
		}
	}
}

// Settled identities never wait for the writer. Missing and unfinished ones do,
// and return what the open write commits.
func TestGetCanonicalManyConfirmsUnpublishedIdentitiesOnTheWriter(t *testing.T) {
	s, db := openStore(t)
	settled := mirroredRow(1)
	if err := s.MirrorCanonical(t.Context(), settled); err != nil {
		t.Fatal(err)
	}
	unfinished, _, err := s.Reserve(t.Context(), reservation())
	if err != nil {
		t.Fatal(err)
	}
	tx, err := db.SQL().BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	b, missing := binding(), mirroredRow(2).ID
	if _, err := tx.Exec(`UPDATE session_catalog SET source_key=?,native_id=?,creation_state='ready' WHERE id=?`, b.SourceKey, b.NativeID, unfinished.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(`INSERT INTO session_remote_metadata SELECT ?,owner_id,platform,source_key,parent_id,origin,origin_id,purged,created_at,updated_at FROM session_remote_metadata`, missing); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if got, err := s.GetCanonicalMany(ctx, []string{settled.ID}); err != nil || len(got) != 1 {
		t.Fatalf("settled identity waited for the writer: %v %v", got, err)
	}
	type result struct {
		rows map[string]Session
		err  error
	}
	waits := db.SQL().Stats().WaitCount
	done := make(chan result, 1)
	go func() {
		rows, err := s.GetCanonicalMany(ctx, []string{settled.ID, unfinished.ID, missing})
		done <- result{rows, err}
	}()
	testutil.WaitFor(t, 5*time.Second, "batch to wait for the open write", func() bool {
		return len(done) == 1 || db.SQL().Stats().WaitCount > waits
	})
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if got := <-done; got.err != nil || len(got.rows) != 3 || got.rows[unfinished.ID].CreationState != Ready || got.rows[missing].OwnerID != "box" {
		t.Fatalf("batch during publication = %+v, %v", got.rows, got.err)
	}
}
