package statev2

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/ocman/ocman/internal/sessioncompaction"
)

func TestCompactionPatchesKeepFirstPositionAndIgnoreReplay(t *testing.T) {
	d := openTestDB(t)
	ctx := t.Context()
	first := json.RawMessage(`{"type":"text","text":"first"}`)
	replacement := json.RawMessage(`[{"type":"text","text":"replacement"}]`)
	put := func(at int64, p sessioncompaction.Patch) {
		t.Helper()
		p.ID, p.ObservedAt = "compaction", at*1e6
		if err := d.RecordCompaction(ctx, "first", "thread", p); err != nil {
			t.Fatal(err)
		}
	}
	get := func() sessioncompaction.Entry {
		t.Helper()
		rows, err := d.SessionCompactions(ctx, "first", "thread")
		if err != nil || len(rows) != 1 {
			t.Fatalf("compactions = %+v, %v", rows, err)
		}
		return rows[0]
	}
	put(100, sessioncompaction.Patch{Chunk: first})
	put(101, sessioncompaction.Patch{Summary: replacement, Status: "completed", Error: json.RawMessage(`"previous error"`)})
	put(102, sessioncompaction.Patch{Chunk: first})
	put(102, sessioncompaction.Patch{Chunk: first})
	if got := get(); got.At != 100 || got.Status != "completed" || len(got.Summary) != 2 || string(got.Summary[0]) != string(replacement[1:len(replacement)-1]) {
		t.Fatalf("unexpected merged entry: %+v", got)
	}
	put(103, sessioncompaction.Patch{Status: "completed"})
	if got := get(); len(got.Summary) != 2 || got.Error != "previous error" {
		t.Fatalf("omitted patches cleared fields: %+v", got)
	}
	put(104, sessioncompaction.Patch{Summary: json.RawMessage(`null`), Error: json.RawMessage(`null`), Status: "completed"})
	if got := get(); got.At != 100 || len(got.Summary) != 0 || got.Error != "" {
		t.Fatalf("null patches did not clear fields: %+v", got)
	}
}

func TestSessionCompactionsStayWithinResponseBudget(t *testing.T) {
	d := openTestDB(t)
	ctx := t.Context()
	block, err := json.Marshal([]map[string]string{{"type": "text", "text": strings.Repeat("a", 300<<10)}})
	if err != nil {
		t.Fatal(err)
	}
	for i, id := range []string{"old", "new"} {
		if err := d.RecordCompaction(ctx, "first", "thread", sessioncompaction.Patch{ID: id, Status: "completed", Summary: block, ObservedAt: int64(i+1) * 1e6}); err != nil {
			t.Fatal(err)
		}
	}
	got, err := d.SessionCompactions(ctx, "first", "thread")
	if err != nil || len(got) != 1 || got[0].ID != "new" || len(got[0].Summary) != 1 {
		t.Fatalf("expected latest summary only: %d entries, %v", len(got), err)
	}
}

func TestCompactionBudgetExcludesStorageMetadata(t *testing.T) {
	d := openTestDB(t)
	text := strings.Repeat("a", 300<<10)
	patch := sessioncompaction.Patch{ID: "compact", Status: "completed", ObservedAt: 1,
		Summary: json.RawMessage(`[{"type":"text","text":"` + text + `"}]`),
		Meta:    json.RawMessage(`{"details":"` + strings.Repeat("b", 230<<10) + `"}`)}
	if err := d.RecordCompaction(t.Context(), "first", "thread", patch); err != nil {
		t.Fatal(err)
	}
	got, err := d.SessionCompactions(t.Context(), "first", "thread")
	if err != nil || len(got) != 1 || len(got[0].Summary) != 1 || !strings.Contains(string(got[0].Summary[0]), text) {
		t.Fatalf("metadata displaced a public summary that fits: entries=%d err=%v", len(got), err)
	}
}
