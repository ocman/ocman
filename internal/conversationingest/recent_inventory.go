package conversationingest

import (
	"context"
	"errors"
	"fmt"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/statev2"
)

// passInventory lists the source for one pass. A source with a cheap recent
// inventory serves routine passes from it. That list never proves absence, so a
// session it lacks is confirmed with a complete inventory first. An explicit
// source-wide repair takes a complete one until it finishes: its checkpoints skip
// sessions it already read, so a retry would not notice a stale entry.
func (w *sourceWorker) passInventory(ctx context.Context, known []statev2.Session, tickets map[string]uint64, repair bool) ([]db.HistoryEntry, int, error) {
	reader, ok := w.source.Reader.(platforms.HistoryRecentReader)
	if !ok || repair {
		return w.inventory(ctx)
	}
	read, cancel := context.WithTimeout(ctx, w.module.deps.InventoryTimeout)
	rows, complete, err := reader.HistoryRecentInventory(read)
	cancel()
	if errors.Is(err, platforms.ErrUnsupported) {
		return w.inventory(ctx)
	}
	deferred, err := inventoryDeferrals(err)
	if err != nil {
		return nil, 0, fmt.Errorf("listing recent history inventory: %w", err)
	}
	// A deferred inventory authorizes no absence, so there is nothing to confirm.
	if complete || deferred > 0 || !w.claimsAbsence(rows, known, tickets) {
		return rows, deferred, nil
	}
	return w.inventory(ctx)
}

// claimsAbsence reports whether a pass over rows would newly declare a stored or
// requested session missing.
func (w *sourceWorker) claimsAbsence(rows []db.HistoryEntry, known []statev2.Session, tickets map[string]uint64) bool {
	present := make(map[string]bool, len(rows))
	for _, entry := range rows {
		present[entry.ID] = true
	}
	for _, session := range known {
		if !session.SourceDeleted && !present[session.SessionID] {
			return true
		}
	}
	w.module.receiptMu.Lock()
	defer w.module.receiptMu.Unlock()
	for id, ticket := range tickets {
		if !present[id] && w.module.readMissing[[2]string{w.source.AdapterID, id}] < ticket {
			return true
		}
	}
	return false
}
