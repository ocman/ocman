package pluginsmod

import (
	"context"
	"sync"
	"time"

	log "github.com/sirupsen/logrus"

	"github.com/ocman/ocman/internal/module"
)

// The conversation reply and session.v1 completion outboxes share one
// delivery schedule.
const (
	// outboxDeliveryBatch bounds one pump pass. Only one delivery per ordering
	// group is ever claimed, so this bounds concurrent conversations/sessions.
	outboxDeliveryBatch = 32
	// outboxRetryBase and outboxRetryMax bound the retry schedule: 5s doubling
	// to a 5 minute ceiling. A provider asking for a longer wait (Slack's
	// Retry-After) is absorbed inside the plugin, which knows the provider's
	// limits; the host only guarantees the backoff stays bounded.
	outboxRetryBase = 5 * time.Second
	outboxRetryMax  = 5 * time.Minute
	// outboxMaxAttempts is where a poison delivery stops consuming its
	// ordering slot and becomes a visible dead letter.
	outboxMaxAttempts = 6
	// Sweep heals missed notifications and wall-clock changes. Known retry
	// deadlines and committed state changes don't wait for it.
	outboxSafetySweep = time.Minute
	// Keep the old recovery cadence for transient errors and full batches.
	outboxRecoveryDelay = 5 * time.Second
	// outboxPruneInterval drops delivered receipts past their retention.
	outboxPruneInterval = time.Hour
	// outboxReconcileInterval is the backstop for OpenCode instances that omit
	// terminal idle/changed events.
	outboxReconcileInterval = 5 * time.Minute
)

// outboxRetryDelay is exponential with a hard ceiling. attempts is the number
// of failures already recorded, so the first retry waits the base.
func outboxRetryDelay(attempts int) time.Duration {
	delay := outboxRetryBase
	for range attempts {
		if delay >= outboxRetryMax/2 {
			return outboxRetryMax
		}
		delay *= 2
	}
	return delay
}

// outbox is the in-process side of one durable plugin outbox: the pump that
// admits due rows to the delivery worker, its retry/prune clock and kicks.
type outbox[T any] struct {
	// name labels the pump loop ("plugin-<name>-pump").
	name string
	// page reads pending ordering heads, in sequence, at a fixed cutoff. It
	// includes future deadlines but only reads payloads for due heads.
	page func(ctx context.Context, after int64, limit int, now int64) ([]T, error)
	// row identifies a row and the plugin it is owed to.
	row  func(T) (id int64, pluginID string, nextAttemptAt int64)
	skip func(T) bool
	// allowed reports whether the plugin may be delivered to right now.
	allowed func(ctx context.Context, pluginID string) (bool, error)
	enqueue func(T)
	// prune drops delivered receipts; pruneFailed is its warning.
	prune       func(ctx context.Context) error
	pruneFailed string
	wake        chan struct{}
	recoverWake chan struct{}

	// inFlight keeps a pump tick during a slow send from delivering the same
	// row twice. It is not state.
	mu       sync.Mutex
	inFlight map[int64]bool
}

// pump admits due heads and returns the earliest eligible persisted deadline,
// or the safety sweep if no eligible retry is pending.
func (o *outbox[T]) pump(ctx context.Context) time.Time {
	now := time.Now()
	cutoff := now.UnixMilli()
	next := now.Add(outboxSafetySweep)
	recovery := now.Add(outboxRecoveryDelay)
	allowed := map[string]bool{}
	var queued int64
	var after int64
	defer func() {
		_ = module.ReportProgress(ctx, module.Progress{Phase: "Checking pending deliveries", Counters: map[string]int64{"queued-deliveries": queued}})
	}()
	for ctx.Err() == nil {
		rows, err := o.page(ctx, after, outboxDeliveryBatch, cutoff)
		if err != nil {
			if ctx.Err() == nil {
				log.WithError(err).WithField("outbox", o.name).Warn("reading plugin delivery heads")
			}
			if recovery.Before(next) {
				return recovery
			}
			return next
		}
		for _, row := range rows {
			id, pluginID, deadline := o.row(row)
			after = id
			if ctx.Err() != nil || (o.skip != nil && o.skip(row)) || o.active(id) {
				continue
			}
			if _, asked := allowed[pluginID]; !asked {
				permitted, err := o.allowed(ctx, pluginID)
				allowed[pluginID] = permitted
				if err != nil && ctx.Err() == nil {
					log.WithError(err).WithFields(log.Fields{"outbox": o.name, "plugin_id": pluginID}).Warn("checking plugin delivery authorization")
					if recovery.Before(next) {
						next = recovery
					}
				}
			}
			if !allowed[pluginID] || ctx.Err() != nil {
				continue
			}
			if deadline > cutoff {
				if due := time.UnixMilli(deadline); due.Before(next) {
					next = due
				}
				continue
			}
			if o.begin(id) {
				o.enqueue(row)
				queued++
				if queued == outboxDeliveryBatch {
					// Look for other groups even if this batch takes a long
					// time to settle. Don't spin scanning a large backlog.
					if recovery.Before(next) {
						return recovery
					}
					return next
				}
			}
		}
		if len(rows) < outboxDeliveryBatch {
			break
		}
	}
	return next
}

// kick coalesces changes and never blocks the producer (which may hold mu).
func (o *outbox[T]) kick() {
	signalOutbox(o.wake)
}

func signalOutbox(ch chan<- struct{}) {
	select {
	case ch <- struct{}{}:
	default:
	}
}

// run is the retry clock and the crash-recovery path: every unacknowledged row
// left by a disconnect or a restart is claimed again here. One immediate pass
// runs at startup, before the first tick.
func (o *outbox[T]) run(ctx context.Context) {
	deliveryName, pruneName := "plugin-"+o.name+"-delivery", "plugin-"+o.name+"-prune"
	defer module.StopSchedule(ctx, deliveryName)
	defer module.StopSchedule(ctx, pruneName)
	timer := time.NewTimer(outboxRecoveryDelay)
	defer timer.Stop()
	var next time.Time
	reset := func(at time.Time) {
		next = at
		timer.Reset(time.Until(at))
	}
	pass := func(ctx context.Context) { reset(o.pump(ctx)) }
	scheduledPass := func() {
		// Keep recovery armed even if observation fails or work panics.
		reset(time.Now().Add(outboxRecoveryDelay))
		module.Scheduled(ctx, deliveryName, outboxSafetySweep, pass)
	}
	prune := time.NewTicker(outboxPruneInterval)
	defer prune.Stop()
	// Startup covers any notification that arrived before the first scan.
	select {
	case <-o.wake:
	default:
	}
	scheduledPass()
	for ctx.Err() == nil {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			scheduledPass()
		case <-o.wake:
			reset(time.Now().Add(outboxRecoveryDelay))
			module.RunWithRecover(deliveryName, func() { pass(ctx) })
		case <-o.recoverWake:
			if at := time.Now().Add(outboxRecoveryDelay); at.Before(next) {
				reset(at)
			}
		case <-prune.C:
			module.Scheduled(ctx, pruneName, outboxPruneInterval, func(ctx context.Context) {
				if err := o.prune(ctx); err != nil {
					module.ReportError(ctx, err)
					log.WithError(err).Warn(o.pruneFailed)
				}
			})
		}
	}
}

func (o *outbox[T]) active(id int64) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.inFlight[id]
}

func (o *outbox[T]) begin(id int64) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.inFlight[id] {
		return false
	}
	if o.inFlight == nil {
		o.inFlight = make(map[int64]bool)
	}
	o.inFlight[id] = true
	return true
}

func (o *outbox[T]) end(id int64) {
	o.mu.Lock()
	delete(o.inFlight, id)
	o.mu.Unlock()
}

// settled wakes only after releasing the claim. If no durable transition was
// made (e.g. identity resolution or a receipt write failed), retry soon but
// don't spin on the same due row or spend its retry budget here.
func (o *outbox[T]) settled(id int64, changed bool) {
	o.end(id)
	if changed {
		o.kick()
	} else {
		signalOutbox(o.recoverWake)
	}
}
