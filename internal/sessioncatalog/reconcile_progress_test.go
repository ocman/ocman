package sessioncatalog

import (
	"context"
	"fmt"
	"slices"
	"testing"

	"github.com/ocman/ocman/internal/startup"
)

func TestReconcileProgressNamesThePlatform(t *testing.T) {
	store, _ := openStore(t)
	sessions := make([]NativeSession, 32)
	for i := range sessions {
		sessions[i] = NativeSession{ID: fmt.Sprintf("native-%d", i), Directory: "/repo"}
	}
	want := []string{"Reconciling codex session identities", "Linking native codex session parents", "Validating codex session parent links"}
	// The second pass takes the shortcut for an unchanged inventory.
	for _, pass := range []string{"new", "unchanged"} {
		var phases []string
		ctx := startup.WithReporter(t.Context(), func(phase string, _, _ int) { phases = append(phases, phase) })
		if _, err := store.Reconcile(ctx, Source{OwnerID: "owner", Platform: "codex", SourceKey: "source"}, sessions); err != nil {
			t.Fatal(err)
		}
		if got := slices.Compact(phases); !slices.Equal(got, want) {
			t.Errorf("%s inventory phases = %q, want %q", pass, got, want)
		}
	}
}

func TestReconcileReportsBeforeCheckingTheInventory(t *testing.T) {
	store, _ := openStore(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel() // the transaction cannot start
	var phases []string
	ctx = startup.WithReporter(ctx, func(phase string, _, _ int) { phases = append(phases, phase) })
	if _, err := store.Reconcile(ctx, Source{OwnerID: "owner", Platform: "codex", SourceKey: "source"}, []NativeSession{{ID: "native"}}); err == nil {
		t.Fatal("reconcile succeeded with a canceled context")
	}
	if want := []string{"Reconciling codex session identities"}; !slices.Equal(phases, want) {
		t.Errorf("phases = %q, want %q before any database work", phases, want)
	}
}
