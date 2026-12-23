package conversationingest

import (
	"errors"
	"time"

	"github.com/ocman/ocman/internal/platforms"
)

// sessionConfined reports a pass whose only shortfall is individual sessions or
// identities: the source was listed and everything else was applied, so nothing
// is lost by retrying just those.
func sessionConfined(err error) bool {
	return errors.Is(err, errSessionsFailed) || errors.Is(err, errDeferred)
}

func (w *sourceWorker) sessionBackedOff(id string) bool {
	retry := w.sessionRetries[id]
	return !retry.due()
}

func (w *sourceWorker) backOffSession(id string, retry retryBackoff) {
	retry.fail()
	if w.sessionRetries == nil {
		w.sessionRetries = map[string]retryBackoff{}
	}
	w.sessionRetries[id] = retry
}

func (w *sourceWorker) sessionFailed(id string, err error) {
	if !sessionConfined(err) { // otherwise the pass recorded the session's own cause
		w.failing[id] = err.Error()
	}
	w.backOffSession(id, w.sessionRetries[id])
}

func (w *sourceWorker) sessionApplied(id string) {
	delete(w.failing, id)
	delete(w.sessionRetries, id)
}

// pruneSessionRetries drops retries whose work something else completed, such
// as a requested read or a confirmed disappearance.
func (w *sourceWorker) pruneSessionRetries(pending map[string]*platforms.HistoryChange, dirty map[string]bool) {
	for id := range w.sessionRetries {
		if _, queued := dirty[id]; !queued && pending[id] == nil {
			delete(w.sessionRetries, id)
		}
	}
}

func (w *sourceWorker) nextSessionRetry() time.Time {
	var next time.Time
	for _, retry := range w.sessionRetries {
		if next.IsZero() || retry.next.Before(next) {
			next = retry.next
		}
	}
	return next
}

// newSessionFailure reports whether a session started failing, or changed its
// cause, since causes was captured.
func (w *sourceWorker) newSessionFailure(causes map[string]string) bool {
	for id := range w.sessionRetries {
		if w.failing[id] != causes[id] {
			return true
		}
	}
	return false
}

// requeue returns unapplied work to the queues without waking the worker, which
// would retry it in a loop; the retry timers do. A sequence may not move on an
// explicit repair, so invalidations are kept independently of the changes.
func (w *sourceWorker) requeue(pending map[string]*platforms.HistoryChange, dirty map[string]bool, catchUp bool) {
	w.mu.Lock()
	for id, force := range dirty {
		w.dirty[id] = w.dirty[id] || force
	}
	w.mu.Unlock()
	w.feedState.mu.Lock()
	defer w.feedState.mu.Unlock()
	for _, change := range pending {
		w.merge(*change)
	}
	w.feedState.catchUp = w.feedState.catchUp || catchUp
}
