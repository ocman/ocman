package conversationingest

import (
	"context"
	"time"

	"github.com/ocman/ocman/internal/module"
	"github.com/ocman/ocman/internal/statev2"
	log "github.com/sirupsen/logrus"
)

const retentionInterval = 5 * time.Minute

func (m *Module) runRawHistoryRetention(ctx context.Context) {
	const name = "raw conversation history retention"
	const outboxName = "conversation outbox retention"
	const toolName = "conversation tool retention"
	const backupName = "conversation backup retention"
	defer module.StopSchedule(ctx, backupName)
	var nextBackupCheck time.Time
	defer module.StopSchedule(ctx, toolName)
	const reclaimName = "conversation page reclamation"
	defer module.StopSchedule(ctx, reclaimName)
	defer module.StopSchedule(ctx, name)
	defer module.StopSchedule(ctx, outboxName)
	timer := time.NewTimer(time.Minute)
	defer timer.Stop()
	// Serialize maintenance on this worker, but only accelerate tool archival.
	toolDelay := time.Minute
	tools := time.NewTimer(toolDelay)
	defer tools.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tools.C:
			next := retentionInterval
			module.Scheduled(ctx, toolName, toolDelay, func(ctx context.Context) {
				next = m.sweepTools(ctx)
			})
			toolDelay = next
			tools.Reset(toolDelay)
			continue
		case <-timer.C:
		}
		module.Scheduled(ctx, name, retentionInterval, m.sweepRawHistory)
		module.Scheduled(ctx, outboxName, retentionInterval, m.pruneChangeOutbox)
		module.Scheduled(ctx, reclaimName, retentionInterval, func(ctx context.Context) {
			if err := m.deps.Store.ReclaimFreePages(ctx); err != nil && ctx.Err() == nil {
				module.ReportError(ctx, err)
				log.WithError(err).Warn("conversation page reclamation failed")
			}
		})
		if time.Now().After(nextBackupCheck) {
			module.Scheduled(ctx, backupName, 24*time.Hour, func(ctx context.Context) {
				if err := m.deps.Store.RotateBackups(ctx, time.Now()); err != nil && ctx.Err() == nil {
					module.ReportError(ctx, err)
					log.WithError(err).Warn("conversation backup rotation failed")
				}
			})
			nextBackupCheck = time.Now().Add(24 * time.Hour)
		}
		timer.Reset(retentionInterval)
	}
}

func (m *Module) sweepTools(ctx context.Context) time.Duration {
	result, err := m.deps.Store.SweepToolHistory(ctx, time.Now())
	if err != nil {
		if ctx.Err() != nil {
			return retentionInterval
		}
		module.ReportError(ctx, err)
		log.WithError(err).Warn("conversation tool cleanup failed")
		return retentionInterval
	}
	if result.Tools > 0 {
		log.WithFields(log.Fields{"tools": result.Tools, "bytes": result.Bytes, "pending": result.Pending}).Info("archived conversation tool details")
	}
	return toolSweepDelay(result)
}

func toolSweepDelay(result statev2.RawHistorySweep) time.Duration {
	if !result.Pending {
		return retentionInterval
	}
	if result.Yielded {
		return time.Minute
	}
	return 15 * time.Second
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
