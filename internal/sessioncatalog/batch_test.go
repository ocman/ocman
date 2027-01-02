package sessioncatalog

import (
	"context"
	"errors"
	"maps"
	"reflect"
	"slices"
	"testing"
)

func TestGetManyMatchesIndividualLookups(t *testing.T) {
	s, _ := openStore(t)
	source := catalogSource()
	if _, err := s.Reconcile(t.Context(), source, []NativeSession{{ID: "one", Directory: "/repo"}, {ID: "two", ParentID: "one", Directory: "/repo"}}); err != nil {
		t.Fatal(err)
	}
	first, err := s.FindBinding(t.Context(), Binding{OwnerID: source.OwnerID, Platform: source.Platform, SourceKey: source.SourceKey, NativeID: "one"})
	if err != nil {
		t.Fatal(err)
	}
	second, err := s.FindBinding(t.Context(), Binding{OwnerID: source.OwnerID, Platform: source.Platform, SourceKey: source.SourceKey, NativeID: "two"})
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.GetMany(t.Context(), []string{first.ID, second.ID, first.ID, "missing"})
	if err != nil || !reflect.DeepEqual(got, map[string]Session{first.ID: first, second.ID: second}) {
		t.Fatalf("batch differs from individual reads: %+v %v", got, err)
	}
	if got, err := s.GetMany(t.Context(), nil); err != nil || len(got) != 0 {
		t.Fatalf("empty batch: %v %v", got, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	for _, ids := range [][]string{nil, {first.ID}} {
		if _, err := s.GetMany(ctx, ids); !errors.Is(err, context.Canceled) {
			t.Fatalf("cancelled batch: %v", err)
		}
	}
	if err := s.read.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetMany(t.Context(), []string{first.ID}); err == nil {
		t.Fatal("closed catalog accepted a batch")
	}
}

func TestFindBindingsMatchesIndividualLookups(t *testing.T) {
	s, _ := openStore(t)
	source := catalogSource()
	if _, err := s.Reconcile(t.Context(), source, []NativeSession{{ID: "one", Directory: "/repo"}, {ID: "two", Directory: "/repo"}}); err != nil {
		t.Fatal(err)
	}
	other := Source{OwnerID: source.OwnerID, Platform: source.Platform, SourceKey: "other-source"}
	if _, err := s.Reconcile(t.Context(), other, []NativeSession{{ID: "three", Directory: "/repo"}}); err != nil {
		t.Fatal(err)
	}
	want := map[string]Session{}
	for _, id := range []string{"one", "two"} {
		row, err := s.FindBinding(t.Context(), Binding{OwnerID: source.OwnerID, Platform: source.Platform, SourceKey: source.SourceKey, NativeID: id})
		if err != nil {
			t.Fatal(err)
		}
		want[id] = row
	}
	got, err := s.FindBindings(t.Context(), source, []string{"one", "two", "one", "three", "missing"})
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("batch differs from individual reads or crossed sources: %+v %v", got, err)
	}
	if got, err := s.FindBindings(t.Context(), source, nil); err != nil || len(got) != 0 {
		t.Fatalf("empty batch: %v %v", got, err)
	}
	if _, err := s.FindBindings(t.Context(), Source{OwnerID: source.OwnerID, Platform: source.Platform}, []string{"one"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("batch without a source key: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	for _, ids := range [][]string{nil, {"one"}} {
		if _, err := s.FindBindings(ctx, source, ids); !errors.Is(err, context.Canceled) {
			t.Fatalf("cancelled batch: %v", err)
		}
	}
	if err := s.read.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.FindBindings(t.Context(), source, []string{"one"}); err == nil {
		t.Fatal("closed catalog accepted a batch")
	}
}

func TestBoundElsewhereReportsOnlyPublishedStrangers(t *testing.T) {
	s, _ := openStore(t)
	source := catalogSource()
	other, platform, owner := source, source, source
	other.SourceKey, platform.Platform, owner.OwnerID = "other-source", "other-platform", "other-owner"
	id := map[string]string{}
	for native, from := range map[string]Source{"own": source, "source": other, "platform": platform, "owner": owner, "purged": other, "unfinished": other} {
		if _, err := s.Reconcile(t.Context(), from, []NativeSession{{ID: native, Directory: "/repo"}}); err != nil {
			t.Fatal(err)
		}
		row, err := s.FindBinding(t.Context(), Binding{OwnerID: from.OwnerID, Platform: from.Platform, SourceKey: from.SourceKey, NativeID: native})
		if err != nil {
			t.Fatal(err)
		}
		id[native] = row.ID
	}
	if _, err := s.db.Exec(`UPDATE session_catalog SET purged=1 WHERE native_id='purged';
		UPDATE session_catalog SET creation_state='configuring' WHERE native_id='unfinished'`); err != nil {
		t.Fatal(err)
	}
	all := append(slices.Collect(maps.Values(id)), "missing")
	got, err := s.BoundElsewhere(t.Context(), source, all)
	want := []string{id["source"], id["platform"], id["owner"]}
	slices.Sort(got)
	slices.Sort(want)
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("bound elsewhere = %q, want %q: %v", got, want, err)
	}
	if got, err := s.BoundElsewhere(t.Context(), source, nil); err != nil || len(got) != 0 {
		t.Errorf("no sessions = %v, %v", got, err)
	}
	if _, err := s.BoundElsewhere(t.Context(), Source{OwnerID: "owner"}, all); !errors.Is(err, ErrInvalid) {
		t.Errorf("incomplete source: %v", err)
	}
	if err := s.read.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.BoundElsewhere(t.Context(), source, all); err == nil {
		t.Error("closed catalog answered")
	}
}
