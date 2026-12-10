package analytics

import (
	"context"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/state"
	"github.com/ocman/ocman/internal/state/statetest"
)

func TestReadSubscriptionUsageHistory_ReadsWhileWriterIsOccupied(t *testing.T) {
	store, err := state.Open(statetest.Path(t), Schema)
	if err != nil {
		t.Fatalf("open state: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	now := time.Now().Truncate(time.Second)
	if _, err := store.SQL().ExecContext(
		t.Context(),
		`INSERT INTO subscription_usage_samples VALUES ('codex', ?, '{"status":"ok","windows":[]}')`,
		now.Add(-time.Minute).UnixMilli(),
	); err != nil {
		t.Fatalf("seed subscription usage: %v", err)
	}

	// Occupy the single writer connection with an open write transaction.
	tx, err := store.SQL().BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatalf("begin writer tx: %v", err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(
		t.Context(),
		`INSERT INTO subscription_usage_samples VALUES ('uncommitted', ?, '{"status":"ok","windows":[]}')`,
		now.UnixMilli(),
	); err != nil {
		t.Fatalf("writer insert: %v", err)
	}

	// A read routed through ReadOnlySQL() must return the committed snapshot
	// immediately without blocking on the occupied writer connection.
	readCtx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	history, err := readSubscriptionUsageHistory(readCtx, store.ReadOnlySQL(), now, 7)
	if err != nil {
		t.Fatalf("readSubscriptionUsageHistory while writer held: %v", err)
	}
	if len(history.Samples) != 1 || history.Samples[0].Provider.Status != "ok" {
		t.Fatalf("got samples %+v, want only committed codex sample", history.Samples)
	}
}
