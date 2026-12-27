package sessioncatalog

import (
	"context"
	"testing"
	"time"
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
		"Get":         func(ctx context.Context) (int, string, error) { return one(s.Get(ctx, row.ID)) },
		"FindBinding": func(ctx context.Context) (int, string, error) { return one(s.FindBinding(ctx, b)) },
		"FindLegacyBinding": func(ctx context.Context) (int, string, error) {
			return one(s.FindLegacyBinding(ctx, b.OwnerID, b.Platform, b.NativeID))
		},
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
