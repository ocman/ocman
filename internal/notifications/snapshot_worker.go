package notifications

import (
	"context"
	"time"

	"github.com/ocman/ocman/internal/module"
	log "github.com/sirupsen/logrus"
)

// Return snapshot errors through the observer rather than both reporting and
// logging them inside module.Every. That produced a second scheduler warning
// and, without an observer, could not propagate the failed iteration at all.
//
// A snapshot runs at start, after a Wake has settled, and every interval as a
// backstop, which wakes do not postpone because only it reads everything again
// without a change to go by. Each snapshot compares current state with the previous one, so it
// never depends on which events arrived: a lost event only waits for the
// backstop.
func (m *Module) runSnapshots(ctx context.Context, interval time.Duration, deliveryWake chan<- struct{}) {
	defer module.StopSchedule(ctx, "web-push")
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		started := time.Now()
		module.RunWithRecover("web-push", func() {
			err := module.RunScheduled(ctx, module.Schedule{Name: "web-push", Title: module.ScheduleTitle("web-push"), Interval: interval}, m.tick)
			if err != nil && ctx.Err() == nil {
				log.WithError(err).WithFields(log.Fields{"job": "web-push", "elapsed_ms": time.Since(started).Milliseconds()}).Warn("checking Web Push notifications")
			}
			select {
			case deliveryWake <- struct{}{}:
			default:
			}
		})
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			m.forget()
		case <-m.wake:
			if !m.settle(ctx, settleDelay(time.Since(started), m.wakeDelay, m.minSnapshotGap)) {
				return
			}
		}
	}
}

// settle waits out a wake's delay, then absorbs any wake that arrived during
// it, since the coming snapshot already covers that change.
func (m *Module) settle(ctx context.Context, delay time.Duration) bool {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
	}
	select {
	case <-m.wake:
	default:
	}
	return true
}

// settleDelay is how long a wake waits: at least wakeDelay, so a burst of
// events becomes one snapshot, and long enough that snapshots start at least
// minGap apart.
func settleDelay(sinceLast, wakeDelay, minGap time.Duration) time.Duration {
	return max(wakeDelay, minGap-sinceLast)
}
