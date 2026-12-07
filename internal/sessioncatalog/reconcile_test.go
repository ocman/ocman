package sessioncatalog

import (
	"errors"
	"testing"
)

func catalogSource() Source {
	b := binding()
	return Source{OwnerID: b.OwnerID, Platform: b.Platform, SourceKey: b.SourceKey}
}

func nativeBinding(id string) Binding { b := binding(); b.NativeID = id; return b }

func TestReconcileBackfillsKnownOriginsWithoutOverwritingCreatedOrigins(t *testing.T) {
	s, _ := openStore(t)
	metadata := NativeSession{ID: "old", Directory: "/repo"}
	if _, err := s.Reconcile(t.Context(), catalogSource(), []NativeSession{metadata}); err != nil {
		t.Fatal(err)
	}
	before, err := s.FindBinding(t.Context(), nativeBinding("old"))
	if err != nil {
		t.Fatal(err)
	}
	metadata.Origin, metadata.OriginID = Factory, "attempt"
	if _, err := s.Reconcile(t.Context(), catalogSource(), []NativeSession{metadata}); err != nil {
		t.Fatal(err)
	}
	after, err := s.FindBinding(t.Context(), nativeBinding("old"))
	if err != nil || after.ID != before.ID || after.Origin != Factory || after.OriginID != "attempt" {
		t.Fatalf("backfill lost origin: %+v %v", after, err)
	}
	metadata.Origin, metadata.OriginID = Routine, "other"
	if _, err := s.Reconcile(t.Context(), catalogSource(), []NativeSession{metadata}); err != nil {
		t.Fatal(err)
	}
	after, err = s.FindBinding(t.Context(), nativeBinding("old"))
	if err != nil || after.Origin != Factory || after.OriginID != "attempt" {
		t.Fatalf("origin rebound: %+v %v", after, err)
	}
}

func TestReconcileRejectsCyclesAtomically(t *testing.T) {
	s, _ := openStore(t)
	_, err := s.Reconcile(t.Context(), catalogSource(), []NativeSession{{ID: "a", ParentID: "b"}, {ID: "b", ParentID: "a"}})
	if !errors.Is(err, ErrInvalid) {
		t.Fatalf("cycle accepted: %v", err)
	}
	if _, err := s.FindBinding(t.Context(), nativeBinding("a")); !errors.Is(err, ErrNotFound) {
		t.Fatalf("partial cycle committed: %v", err)
	}
	if _, err := s.Reconcile(t.Context(), catalogSource(), []NativeSession{{ID: "a", ParentID: "b"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Reconcile(t.Context(), catalogSource(), []NativeSession{{ID: "b", ParentID: "a"}}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("late cycle accepted: %v", err)
	}
}

func TestReconcileAllowsEmptyHistoricalDirectoryAndSeparatesSources(t *testing.T) {
	s, _ := openStore(t)
	if _, err := s.Reconcile(t.Context(), catalogSource(), []NativeSession{{ID: "same"}}); err != nil {
		t.Fatal(err)
	}
	first, err := s.FindBinding(t.Context(), nativeBinding("same"))
	if err != nil {
		t.Fatal(err)
	}
	other := catalogSource()
	other.SourceKey = "other"
	if _, err := s.Reconcile(t.Context(), other, []NativeSession{{ID: "same"}}); err != nil {
		t.Fatal(err)
	}
	b := nativeBinding("same")
	b.SourceKey = other.SourceKey
	second, err := s.FindBinding(t.Context(), b)
	if err != nil || first.ID == second.ID {
		t.Fatalf("sources merged: %+v %+v %v", first, second, err)
	}
}
