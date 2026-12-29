package sessioncatalog

import (
	"path/filepath"
	"testing"

	"github.com/ocman/ocman/internal/state"
)

func TestReconcileMarksUnknownCreationTimes(t *testing.T) {
	s, _ := openStore(t)
	metadata := []NativeSession{{ID: "known", CreatedAt: 1790841600456}, {ID: "unknown"}}
	// Rediscovery with a known time keeps the stored one, so also its mark.
	for range 2 {
		if _, err := s.Reconcile(t.Context(), catalogSource(), metadata); err != nil {
			t.Fatal(err)
		}
		for id, want := range map[string]bool{"known": false, "unknown": true} {
			if row, err := s.FindBinding(t.Context(), nativeBinding(id)); err != nil || row.CreatedEstimated != want {
				t.Fatalf("%s: %+v %v", id, row, err)
			}
		}
		metadata[1].CreatedAt = 1790841600456
	}
	if row, _, err := s.Reserve(t.Context(), reservation()); err != nil || row.CreatedEstimated {
		t.Fatalf("reserved: %+v %v", row, err)
	}
}

func TestMigrationMarksRecognizableDiscoveryTimes(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.db")
	old := Schema
	old.Migrations = Schema.Migrations[:9]
	db, err := state.Open(path, old)
	if err != nil {
		t.Fatal(err)
	}
	const id = "ocm_00000000-0000-4000-8000-00000000000"
	for i, row := range []struct {
		origin           string
		created, updated int
	}{{"external", 500, 500}, {"external", 100, 500}, {"user", 500, 500}} {
		if _, err := db.SQL().Exec(`INSERT INTO session_catalog(id,owner_id,platform,directory,title,origin,creation_state,source_key,native_id,created_at,updated_at)
			VALUES(?||?,'owner','opencode','/repo','',?,'ready','source',?,?,?)`, id, i, row.origin, i, row.created, row.updated); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if db, err = state.Open(path, Schema); err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s, err := New(db)
	if err != nil {
		t.Fatal(err)
	}
	for suffix, want := range map[string]bool{"0": true, "1": false, "2": false} {
		if row, err := s.Get(t.Context(), id+suffix); err != nil || row.CreatedEstimated != want {
			t.Errorf("%s: %+v %v", suffix, row, err)
		}
	}
}
