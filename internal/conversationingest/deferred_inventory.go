package conversationingest

import (
	"context"
	"errors"
	"fmt"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
)

func (w *sourceWorker) inventory(ctx context.Context) ([]db.HistoryEntry, int, error) {
	read, cancel := context.WithTimeout(ctx, w.module.deps.InventoryTimeout)
	defer cancel()
	rows, deferred, err := readInventory(read, w.source.Reader)
	if err != nil {
		return nil, 0, fmt.Errorf("listing history inventory: %w", err)
	}
	return rows, deferred, nil
}

func inventoryDeferrals(err error) (int, error) {
	var deferred *platforms.HistoryDeferred
	if errors.As(err, &deferred) && deferred.Count > 0 {
		return deferred.Count, nil
	}
	return 0, err
}

func readInventory(ctx context.Context, reader platforms.HistoryReader) ([]db.HistoryEntry, int, error) {
	rows, err := reader.HistoryInventory(ctx)
	deferred, err := inventoryDeferrals(err)
	return rows, deferred, err
}
