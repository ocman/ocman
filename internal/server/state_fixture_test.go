package server

import (
	"testing"

	"github.com/ocman/ocman/internal/state/statetest"
)

func BenchmarkOpenTestStateDB(b *testing.B) {
	for b.Loop() {
		if err := statetest.Open(b, ModuleSchemas()...).Close(); err != nil {
			b.Fatal(err)
		}
	}
}
