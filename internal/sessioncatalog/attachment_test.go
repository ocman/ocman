package sessioncatalog

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/ocman/ocman/internal/state"
)

func TestAttachedNativeIdentitySurvivesRestartAndConfirmedDisposal(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.db")
	db, err := state.Open(path, Schema)
	if err != nil {
		t.Fatal(err)
	}
	s, err := New(db)
	if err != nil {
		t.Fatal(err)
	}
	row, _, err := s.Reserve(t.Context(), reservation())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Attach(t.Context(), row.ID, binding()); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = state.Open(path, Schema)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	s, err = New(db)
	if err != nil {
		t.Fatal(err)
	}
	replayed, created, err := s.Reserve(t.Context(), reservation())
	if err != nil || created || replayed.ID != row.ID || replayed.NativeID != binding().NativeID || replayed.CreationState != Configuring {
		t.Fatalf("restart lost native binding: %+v %v %v", replayed, created, err)
	}
	failed, err := s.Fail(t.Context(), row.ID, "configuration failed; native session disposed")
	if err != nil || failed.CreationState != CreationFailed || failed.NativeID != binding().NativeID {
		t.Fatalf("disposal lost identity: %+v %v", failed, err)
	}
	if _, err := s.Bind(t.Context(), row.ID, binding()); !errors.Is(err, ErrTransition) {
		t.Fatalf("failed native binding reused: %v", err)
	}
}
