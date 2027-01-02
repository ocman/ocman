package sqliteutil

import (
	"testing"

	"modernc.org/memory"
)

// SQLite takes its memory from modernc.org/memory, outside the Go heap. A cached
// page is one 4 KiB database page plus a few hundred bytes of bookkeeping.
// Allocators before v1.13 rounded that up to 8 KiB, so every page cache used
// about twice its cache_size.
func TestSQLiteAllocatorFitsCachedPages(t *testing.T) {
	const request = 4096 + 272
	var a memory.Allocator
	defer a.Close()
	p, err := a.UintptrMalloc(request)
	if err != nil {
		t.Fatal(err)
	}
	if got := memory.UintptrUsableSize(p); got > request*5/4 {
		t.Fatalf("a %d-byte cached page takes %d bytes", request, got)
	}
}
