package conversationingest

import (
	"context"
	"time"

	"github.com/ocman/ocman/internal/module"
	log "github.com/sirupsen/logrus"
)

func (m *Module) runRawHistoryRetention(ctx context.Context) {
	const name = "raw conversation history retention"
	const outboxName = "conversation outbox retention"
	const interval = 5 * time.Minute
	defer module.StopSchedule(ctx, name)
	defer module.StopSchedule(ctx, outboxName)
	timer := time.NewTimer(time.Minute)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		module.Scheduled(ctx, name, interval, m.sweepRawHistory)
		module.Scheduled(ctx, outboxName, interval, m.pruneChangeOutbox)
		timer.Reset(interval)
	}
}

func (m *Module) pruneChangeOutbox(ctx context.Context) {
	deleted, err := m.deps.Store.PruneChangeOutbox(ctx)
	if err != nil {
		if ctx.Err() == nil {
			module.ReportError(ctx, err)
			log.WithError(err).Warn("change outbox prune failed")
		}
		return
	}
	if deleted > 0 {
		log.WithField("rows", deleted).Info("change outbox prune slice processed")
	}
}

func (m *Module) sweepRawHistory(ctx context.Context) {
	store := m.deps.Store
	result, err := store.SweepRawHistory(ctx, time.Now())
	entry := log.WithFields(log.Fields{
		"messages":  result.Messages,
		"snapshots": result.Snapshots,
		"bytes":     result.Bytes,
		"pending":   result.Pending,
	})
	if err != nil {
		if ctx.Err() == nil {
			entry.WithError(err).Warn("raw conversation history sweep failed")
		}
		return
	}
	if result.Messages != 0 || result.Snapshots != 0 {
		entry.Info("raw conversation history sweep slice processed")
	}
}
