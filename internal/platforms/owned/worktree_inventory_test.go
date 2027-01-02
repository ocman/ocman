package owned

import (
	"context"
	"reflect"
	"testing"

	"github.com/ocman/ocman/internal/worktreecleanup"
)

// Hubs read an owner through this adapter, while the owner reads its database.
// Cleanup compares both, and a differing time would restart every grace period.
func TestStoredCleanupInventoryMatchesAdapter(t *testing.T) {
	a, _, id := storedFixture(t)
	want, err := a.WorktreeSessions(t.Context())
	if err != nil || len(want) != 1 {
		t.Fatalf("adapter = %+v, %v", want, err)
	}
	stored := worktreecleanup.StoredSessions{History: a.history, Catalog: a.store, Owner: a.owner,
		Halts:      func(context.Context) (map[string]int64, error) { return nil, nil },
		Connection: func(context.Context, string, string) (string, error) { return "", nil }}
	rows, err := stored.Read(t.Context(), func(string) bool { return true })
	if err != nil || len(rows) != 1 {
		t.Fatalf("stored = %+v, %v", rows, err)
	}
	got, adapter := rows[0], want[0]
	if got.ID != id || got.Platform != string(a.ID()) || got.Directory != adapter.Directory || got.SourceChild != adapter.SourceChild ||
		got.TimeUpdated != adapter.TimeUpdated || got.LastMessageAt != adapter.LastMessageAt || got.LastUserPromptAt != adapter.LastUserPromptAt ||
		got.LastTurnCompletedAt != adapter.LastTurnCompletedAt || got.LastHaltAt != adapter.LastHaltAt {
		t.Errorf("stored %+v, adapter %+v", got.Session, adapter)
	}
	// The final check of one checkout reads only its sessions.
	for directory, want := range map[string][]worktreecleanup.StoredSession{got.Directory: rows, "/nowhere": nil} {
		scoped, err := stored.ReadIn(t.Context(), func(string) bool { return true }, func(dir string) bool { return dir == directory })
		if err != nil || !reflect.DeepEqual(scoped, want) {
			t.Errorf("%s: scoped %+v, stored %+v: %v", directory, scoped, want, err)
		}
	}
}
