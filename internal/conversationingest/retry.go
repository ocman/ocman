package conversationingest

import (
	"errors"
	"time"
)

var errDeferred = errors.New("history snapshot is still changing; retry required")

// errSessionsFailed reports a pass that ran to its end: the failed sessions are
// in w.failing and everything else was applied.
var errSessionsFailed = errors.New("sessions failed; history was not fully verified")

func (w *sourceWorker) requireComplete(err error) error {
	if err == nil && w.last.Counters["deferred"] > 0 {
		return errDeferred
	}
	return err
}

// Failure retries are bounded, independent of new source events, and never
// turn healthy event-fed sources back into periodic content polling.
type retryBackoff struct {
	next  time.Time
	delay time.Duration
}

func (r *retryBackoff) due() bool { return !time.Now().Before(r.next) }
func (r *retryBackoff) fail()     { r.failWithin(100*time.Millisecond, 30*time.Second) }

// failWithin doubles the delay from first up to limit.
func (r *retryBackoff) failWithin(first, limit time.Duration) {
	if r.delay == 0 {
		r.delay = first
	} else {
		r.delay = min(2*r.delay, limit)
	}
	r.next = time.Now().Add(r.delay)
}
