package module

import (
	"context"
	"time"

	log "github.com/sirupsen/logrus"
)

// Schedule describes an owner-local recurring job, not its timer or executor.
type Schedule struct {
	Name, Title, Scope string
	Interval           time.Duration
	// Trigger completes "Runs ..." for a job that only runs once something asks
	// for it. Interval is then its retry delay, not a standing cadence.
	Trigger string
}

// StopSchedule clears a job's next-run hint when its loop exits or goes quiet.
// It reports whether the hint is cleared, so a loop that lives on can retry.
func StopSchedule(ctx context.Context, name string) bool {
	if observer, ok := ctx.Value(scheduleObserverKey{}).(interface {
		StopSchedule(context.Context, string) error
	}); ok {
		if err := observer.StopSchedule(ctx, name); err != nil {
			if ctx.Err() == nil {
				log.WithError(err).WithField("job", name).Warn("stopping scheduled task observation")
			}
			return false
		}
	}
	return true
}

type ScheduleObserver interface {
	ObserveSchedule(context.Context, Schedule, func(context.Context) error) error
}

type scheduleObserverKey struct{}

func WithScheduleObserver(ctx context.Context, observer ScheduleObserver) context.Context {
	return context.WithValue(ctx, scheduleObserverKey{}, observer)
}

// RunScheduled retains the caller's execution and cancellation semantics.
// Observation must not enqueue jobs behind the work they inspect or maintain.
func RunScheduled(ctx context.Context, schedule Schedule, work func(context.Context) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if observer, ok := ctx.Value(scheduleObserverKey{}).(ScheduleObserver); ok {
		return observer.ObserveSchedule(ctx, schedule, work)
	}
	return work(ctx)
}

// AdaptiveScheduled returns the delay selected by work for the caller's timer.
func AdaptiveScheduled(ctx context.Context, name string, fallback time.Duration, work func(context.Context) time.Duration) time.Duration {
	next := fallback
	Scheduled(ctx, name, fallback, func(ctx context.Context) {
		if delay := work(ctx); delay >= time.Millisecond {
			next = delay
			if reporter, ok := ctx.Value(progressKey{}).(interface{ SetScheduleDelay(time.Duration) }); ok {
				reporter.SetScheduleDelay(next)
			}
		}
	})
	return next
}

// Scheduled observes one iteration of an existing timer or event-driven loop.
func Scheduled(ctx context.Context, name string, interval time.Duration, work func(context.Context)) {
	observe(ctx, Schedule{Name: name, Title: ScheduleTitle(name), Interval: interval}, work)
}

// OnDemand observes one attempt of a job that runs only after a request and
// retries until it succeeds. Callers skip it entirely while nothing is requested.
func OnDemand(ctx context.Context, name, trigger string, retry time.Duration, work func(context.Context)) {
	observe(ctx, Schedule{Name: name, Title: ScheduleTitle(name), Interval: retry, Trigger: trigger}, work)
}

func observe(ctx context.Context, schedule Schedule, work func(context.Context)) {
	RunWithRecover(schedule.Name, func() {
		err := RunScheduled(ctx, schedule, func(ctx context.Context) error { work(ctx); return nil })
		if err != nil && ctx.Err() == nil {
			log.WithError(err).WithField("job", schedule.Name).Warn("scheduled background task failed")
		}
	})
}
