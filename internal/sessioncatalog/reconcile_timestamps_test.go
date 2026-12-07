package sessioncatalog

import (
	"fmt"
	"testing"
)

func TestReconcileDoesNotRepairExistingCreationTimestamps(t *testing.T) {
	for _, size := range []int{1, 32} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			s, _ := openStore(t)
			metadata := make([]NativeSession, size)
			for i := range metadata {
				metadata[i] = NativeSession{ID: fmt.Sprintf("native-%d", i)}
			}
			if _, err := s.Reconcile(t.Context(), catalogSource(), metadata); err != nil {
				t.Fatal(err)
			}
			before, err := s.FindBinding(t.Context(), nativeBinding(metadata[0].ID))
			if err != nil {
				t.Fatal(err)
			}
			for i := range metadata {
				metadata[i].CreatedAt = 1790841600456
			}
			for _, rename := range []bool{false, true} {
				if rename {
					metadata[0].Title = "changed metadata"
				}
				result, err := s.Reconcile(t.Context(), catalogSource(), metadata)
				if err != nil || result.Created != 0 {
					t.Fatalf("rediscovery: %+v %v", result, err)
				}
				after, err := s.Get(t.Context(), before.ID)
				if err != nil || after.CreatedAt != before.CreatedAt || (!rename && after.UpdatedAt != before.UpdatedAt) {
					t.Fatalf("rediscovery repaired timestamps: before=%+v after=%+v err=%v", before, after, err)
				}
			}
		})
	}
}

func TestReconcilePreservesReservedCreationTimestamp(t *testing.T) {
	s, _ := openStore(t)
	reserved, _, err := s.Reserve(t.Context(), reservation())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Bind(t.Context(), reserved.ID, binding()); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Reconcile(t.Context(), catalogSource(), []NativeSession{{ID: binding().NativeID, CreatedAt: 1790841600456}}); err != nil {
		t.Fatal(err)
	}
	after, err := s.Get(t.Context(), reserved.ID)
	if err != nil || after.CreatedAt != reserved.CreatedAt {
		t.Fatalf("native discovery changed reserved creation time: %+v %v", after, err)
	}
}
