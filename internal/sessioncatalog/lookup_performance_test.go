package sessioncatalog

import (
	"fmt"
	"testing"
)

func BenchmarkReconcileInventory(b *testing.B) {
	for _, count := range []int{100, 1000} {
		b.Run(fmt.Sprint(count), func(b *testing.B) {
			s, _ := openStore(b)
			rows := make([]NativeSession, count)
			for i := range rows {
				rows[i] = NativeSession{ID: fmt.Sprint(i), Directory: "/repo"}
				if i > 0 {
					rows[i].ParentID = "0"
				}
			}
			if _, err := s.Reconcile(b.Context(), catalogSource(), rows); err != nil {
				b.Fatal(err)
			}
			b.ResetTimer()
			for b.Loop() {
				if _, err := s.Reconcile(b.Context(), catalogSource(), rows); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
