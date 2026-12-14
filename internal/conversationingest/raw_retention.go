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
	const toolName = "conversation tool retention"
	const backupName = "conversation backup retention"
	defer module.StopSchedule(ctx, backupName)
	var nextBackupCheck time.Time
	defer module.StopSchedule(ctx, toolName)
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
		module.Scheduled(ctx, toolName, interval, m.sweepTools)
		if time.Now().After(nextBackupCheck) {
			module.Scheduled(ctx, backupName, 24*time.Hour, func(ctx context.Context) {
				if err := m.deps.Store.RotateBackups(ctx, time.Now()); err != nil && ctx.Err() == nil {
					module.ReportError(ctx, err)
					log.WithError(err).Warn("conversation backup rotation failed")
				}
			})
			nextBackupCheck = time.Now().Add(24 * time.Hour)
		}
		timer.Reset(interval)
	}
}

func (m *Module) sweepTools(ctx context.Context) {
	result, err := m.deps.Store.SweepToolHistory(ctx, time.Now())
	if err == nil {
		err = m.deps.Store.ReclaimFreePages(ctx)
	}
	if err != nil && ctx.Err() == nil {
		module.ReportError(ctx, err)
		log.WithError(err).Warn("conversation tool cleanup failed")
	} else if result.Tools > 0 {
		log.WithFields(log.Fields{"tools": result.Tools, "bytes": result.Bytes, "pending": result.Pending}).Info("archived conversation tool details")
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
