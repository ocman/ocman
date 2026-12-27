package claudeprovider

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/ocman/ocman/internal/db"
)

// A listing overlays every transcript from one read of the shared ownership
// file, and that read sees what another supervisor wrote just before it.
func TestSessionListingReadsOwnershipOnce(t *testing.T) {
	const transcripts = 25
	h, path := listHandler(t, transcripts)
	reads := 0
	setHook(t, func(point, _ string) {
		if point == "sync-owned" {
			reads++
		}
	})
	list := func() map[string]db.Session {
		t.Helper()
		reads = 0
		rows, err := h.list(httptest.NewRequest(http.MethodGet, "/sessions", nil))
		if err != nil {
			t.Fatal(err)
		}
		if reads != 1 {
			t.Errorf("listing %d sessions read the ownership file %d times, want 1", len(rows), reads)
		}
		out := map[string]db.Session{}
		for _, s := range rows {
			out[s.ID] = s
		}
		return out
	}
	if rows := list(); len(rows) != transcripts {
		t.Fatalf("listed %d sessions, want %d", len(rows), transcripts)
	}
	id := transcriptID(3)
	writeOwned(t, path, map[string]owned{id: {Directory: "/work", Title: "Renamed elsewhere", Started: true}, "new": {Directory: "/work", Title: "Pending"}})
	rows := list()
	if len(rows) != transcripts+1 || rows[id].Title != "Renamed elsewhere" || rows["new"].Title != "Pending" {
		t.Fatalf("listing missed another supervisor's write: %d rows, %+v", len(rows), rows[id])
	}
}

func BenchmarkSessionListing(b *testing.B) {
	h, path := listHandler(b, 600)
	entries := map[string]owned{}
	for i := range 464 {
		entries[transcriptID(i)] = owned{Directory: "/work/some/project/directory", ProjectRoot: "/work/some/project", Title: "A session title of ordinary length", Created: 1, Started: true, Config: "/config"}
	}
	writeOwned(b, path, entries)
	r := httptest.NewRequest(http.MethodGet, "/sessions", nil)
	b.ReportAllocs()
	for b.Loop() {
		if _, err := h.list(r); err != nil {
			b.Fatal(err)
		}
	}
}

func transcriptID(i int) string { return fmt.Sprintf("%08d-0000-4000-8000-000000000000", i) }

func writeOwned(t testing.TB, path string, entries map[string]owned) {
	t.Helper()
	data, err := json.Marshal(entries)
	if err == nil {
		err = os.WriteFile(path, data, 0o600)
	}
	if err != nil {
		t.Fatal(err)
	}
}

// listHandler serves n indexed transcripts and an ownership file.
func listHandler(t testing.TB, n int) (*handler, string) {
	t.Helper()
	dir := t.TempDir()
	project := filepath.Join(dir, "projects", "project")
	if err := os.MkdirAll(project, 0o700); err != nil {
		t.Fatal(err)
	}
	for i := range n {
		line := fmt.Sprintf(`{"type":"user","uuid":"u-%d","cwd":"/work","sessionId":%q,"timestamp":"2026-10-22T10:00:00Z","message":{"role":"user","content":"prompt"}}`+"\n", i, transcriptID(i))
		if err := os.WriteFile(filepath.Join(project, transcriptID(i)+".jsonl"), []byte(line), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	idx, err := OpenIndex(filepath.Join(dir, "index.db"), dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = idx.Close() })
	if err := idx.Sync(t.Context()); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "owned.json")
	writeOwned(t, path, map[string]owned{})
	l := newLive(idx, Options{StatePath: path, ConfigDir: dir}, "2.1.220")
	t.Cleanup(l.stop)
	return &handler{idx: idx, live: l}, path
}
