package sessioncatalog

import (
	"context"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/testutil"
)

// Reconcile, imports and migrations can hold state.db's only writer connection
// for a long time. Lookups must answer from the last committed state meanwhile.
func TestLookupsProceedWhileWriteTransactionIsOpen(t *testing.T) {
	s, db := openStore(t)
	b := binding()
	row, _, err := s.Reserve(t.Context(), reservation())
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetBackgroundLifecycle(t.Context(), row.ID, "task", "service"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.SQL().Exec(`UPDATE session_catalog SET source_key=?,native_id=?,creation_state='ready' WHERE id=?`, b.SourceKey, b.NativeID, row.ID); err != nil {
		t.Fatal(err)
	}
	source := Source{OwnerID: b.OwnerID, Platform: b.Platform, SourceKey: b.SourceKey}

	req := reservation()
	req.RequestKey, req.OwnerID = "failed", "machine-2"
	failed, _, err := s.Reserve(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Fail(t.Context(), failed.ID, "launch failed"); err != nil {
		t.Fatal(err)
	}

	tx, err := db.SQL().BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`UPDATE session_catalog SET title='uncommitted'`); err != nil {
		t.Fatal(err)
	}

	one := func(got Session, err error) (int, string, error) {
		if err != nil {
			return 0, "", err
		}
		return 1, got.Title, nil
	}
	for name, read := range map[string]func(context.Context) (int, string, error){
		"Get":          func(ctx context.Context) (int, string, error) { return one(s.Get(ctx, row.ID)) },
		"Get failed":   func(ctx context.Context) (int, string, error) { return one(s.Get(ctx, failed.ID)) },
		"FindBinding":  func(ctx context.Context) (int, string, error) { return one(s.FindBinding(ctx, b)) },
		"GetCanonical": func(ctx context.Context) (int, string, error) { return one(s.GetCanonical(ctx, row.ID)) },
		"GetMany": func(ctx context.Context) (int, string, error) {
			got, err := s.GetMany(ctx, []string{row.ID})
			return len(got), got[row.ID].Title, err
		},
		"FindBindings": func(ctx context.Context) (int, string, error) {
			got, err := s.FindBindings(ctx, source, []string{b.NativeID})
			return len(got), got[b.NativeID].Title, err
		},
		"List": func(ctx context.Context) (int, string, error) {
			got, err := s.List(ctx, b.OwnerID, 10, 0)
			if err != nil || len(got) == 0 {
				return 0, "", err
			}
			return len(got), got[0].Title, nil
		},
		"IDsByOrigin": func(ctx context.Context) (int, string, error) {
			got, err := s.IDsByOrigin(ctx, b.OwnerID, Routine)
			return len(got), row.Title, err
		},
		"AnalyticsOrigins": func(ctx context.Context) (int, string, error) {
			got, err := s.AnalyticsOrigins(ctx, [][3]string{{b.OwnerID, b.Platform, row.ID}})
			return len(got), row.Title, err
		},
		"BackgroundLifecycles": func(ctx context.Context) (int, string, error) {
			got, err := s.BackgroundLifecycles(ctx, b.OwnerID, b.Platform, b.SourceKey)
			return len(got), row.Title, err
		},
		"FilePath": func(ctx context.Context) (int, string, error) {
			path, err := s.FilePath(ctx)
			if path == "" {
				return 0, "", err
			}
			return 1, row.Title, err
		},
	} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
			defer cancel()
			n, title, err := read(ctx)
			if err != nil {
				t.Fatalf("read waited for the open write transaction: %v", err)
			}
			if n != 1 || title != row.Title {
				t.Fatalf("got %d rows titled %q; want the committed row %q", n, title, row.Title)
			}
		})
	}
}

// Missing and unfinished identities are not final while a write is open: the
// lookup must wait and return what that write commits.
func TestLookupsConfirmUnpublishedIdentitiesOnTheWriter(t *testing.T) {
	for name, find := range map[string]func(*Store, context.Context, string) (Session, error){
		"Get":          (*Store).Get,
		"GetCanonical": func(s *Store, ctx context.Context, id string) (Session, error) { return s.GetCanonical(ctx, id) },
		"FindBinding":  func(s *Store, ctx context.Context, _ string) (Session, error) { return s.FindBinding(ctx, binding()) },
	} {
		t.Run(name, func(t *testing.T) {
			s, db := openStore(t)
			row, _, err := s.Reserve(t.Context(), reservation())
			if err != nil {
				t.Fatal(err)
			}
			tx, err := db.SQL().BeginTx(t.Context(), nil)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = tx.Rollback() }()
			b := binding()
			if _, err := tx.Exec(`UPDATE session_catalog SET source_key=?,native_id=?,creation_state='ready' WHERE id=?`, b.SourceKey, b.NativeID, row.ID); err != nil {
				t.Fatal(err)
			}
			type result struct {
				row Session
				err error
			}
			waits := db.SQL().Stats().WaitCount
			done := make(chan result, 1)
			go func() {
				got, err := find(s, t.Context(), row.ID)
				done <- result{got, err}
			}()
			testutil.WaitFor(t, 5*time.Second, "lookup to wait for the open write", func() bool {
				return len(done) == 1 || db.SQL().Stats().WaitCount > waits
			})
			if err := tx.Commit(); err != nil {
				t.Fatal(err)
			}
			if got := <-done; got.err != nil || got.row.ID != row.ID || got.row.CreationState != Ready {
				t.Fatalf("lookup during publication = %+v, %v; want the published session", got.row, got.err)
			}
		})
	}
}
