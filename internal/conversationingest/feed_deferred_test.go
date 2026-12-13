package conversationingest

import (
	"errors"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/platforms"
)

// An identity deferred while its creation is in progress made every feed
// retry, up to twice a minute, re-inventory the whole source. Live changes
// still retry promptly, but the catch-up waits for its own slower schedule.
func TestFeedDefersCatchUpForPendingIdentitiesWithoutPolling(t *testing.T) {
	f := newFakeFeed()
	w, _ := feedImporter(t, f)
	w.drainFeed(t.Context())
	if w.lastFailure != "" {
		t.Fatalf("initial catch-up: %s", w.lastFailure)
	}
	w.feedState.connected = true

	f.inventoryErr = &platforms.HistoryDeferred{Count: 1, Err: errors.New("creation in progress")}
	w.feedState.catchUp = true
	w.mu.Lock()
	w.dirty[""] = true // a source-wide repair request
	w.mu.Unlock()
	w.drainFeed(t.Context())
	if w.lastFailure == "" {
		t.Fatal("deferred identity reported a complete catch-up")
	}
	w.mu.Lock()
	_, repair := w.dirty[""]
	w.mu.Unlock()
	if w.feedState.catchUp || repair {
		t.Fatalf("deferred identity requested an immediate catch-up: catchUp=%v repair=%v", w.feedState.catchUp, repair)
	}
	if w.deferredRetry.next.IsZero() {
		t.Fatal("deferred identity scheduled no catch-up")
	}

	f.mu.Lock()
	inventories := f.inventories
	f.mu.Unlock()
	w.drainFeed(t.Context()) // the failure retry
	w.feedTick()             // a poll interval before the catch-up is due
	w.drainFeed(t.Context())
	f.mu.Lock()
	retried := f.inventories
	f.mu.Unlock()
	if retried != inventories {
		t.Fatalf("retries re-read the inventory %d times", retried-inventories)
	}
	if _, ready := w.module.ReadyInstances(); ready {
		t.Fatal("source with a deferred identity reported complete history")
	}

	w.deferredRetry.next = time.Now().Add(-time.Second)
	w.feedTick()
	if !w.feedState.catchUp {
		t.Fatal("due catch-up was not requested")
	}
	f.inventoryErr = nil
	w.drainFeed(t.Context())
	if w.lastFailure != "" || !w.deferredRetry.next.IsZero() {
		t.Fatalf("resolved identity left a deferred catch-up: %q %+v", w.lastFailure, w.deferredRetry)
	}
	w.feedTick()
	if _, ready := w.module.ReadyInstances(); !ready {
		t.Fatal("resolved source did not report readiness")
	}
}

func TestDeferredCatchUpBacksOffToItsLimit(t *testing.T) {
	var r retryBackoff
	r.failWithin(time.Second, 4*time.Second)
	if r.delay != time.Second {
		t.Fatalf("first delay %v", r.delay)
	}
	for range 5 {
		r.failWithin(time.Second, 4*time.Second)
	}
	if r.delay != 4*time.Second || time.Until(r.next) > 4*time.Second {
		t.Fatalf("delay %v next in %v", r.delay, time.Until(r.next))
	}
}
