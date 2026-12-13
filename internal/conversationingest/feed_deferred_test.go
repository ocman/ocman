package conversationingest

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/statev2"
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

// While a catch-up waits on a pending identity, the running worker still
// retries a failed live read promptly, without repeated inventories or
// reporting the source's history complete.
func TestDeferredCatchUpKeepsRetryingLiveChanges(t *testing.T) {
	f := newFakeFeed()
	f.inventoryErr = &platforms.HistoryDeferred{Count: 1, Err: errors.New("creation in progress")}
	store, err := statev2.Open(t.TempDir() + "/statev2.db")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	gate := make(chan struct{})
	m := NewModule(Deps{Store: store, OwnerID: "owner", PollInterval: time.Hour, Debounce: time.Millisecond, ReadTimeout: time.Second,
		Sources: []Source{{AdapterID: "feed", Reader: gatedFeed{fakeFeed: f, gate: gate}}}})
	var done sync.WaitGroup
	defer done.Wait()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done.Go(func() { m.Run(ctx) })
	waitFor := func(what string, ok func() bool) {
		t.Helper()
		for deadline := time.Now().Add(5 * time.Second); !ok(); time.Sleep(5 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatal(what)
			}
		}
	}
	receipt := func(want string) func() bool {
		return func() bool {
			got, err := store.SourceValue(t.Context(), m.instanceFor("feed"), "read-ready/session")
			return err == nil && got == want
		}
	}
	counts := func() (inventories, connects, liveReads int) {
		f.mu.Lock()
		defer f.mu.Unlock()
		return f.inventories, f.connects, len(f.messageReads)
	}
	// The startup catch-up runs before the feed may connect, and the
	// connection then requests exactly one more: both are deferred.
	waitFor("readable session was not imported", receipt("seq:3"))
	waitFor("startup catch-up did not finish", func() bool { inventories, _, _ := counts(); return inventories == 1 })
	close(gate)
	waitFor("connection did not catch up", func() bool { inventories, connects, _ := counts(); return connects == 1 && inventories == 2 })
	settled := 2

	f.mu.Lock()
	f.messageErr = errors.New("transient read failure")
	f.mu.Unlock()
	f.changes <- platforms.HistoryChange{SessionID: "session", Seq: 4, MessageIDs: []string{"message"}}
	waitFor("live read was not attempted", func() bool { _, _, reads := counts(); return reads >= 1 })
	f.mu.Lock()
	f.messageErr = nil
	f.mu.Unlock()
	waitFor("failed live read was not retried", receipt("seq:4"))

	// A failed drain requests one catch-up, as it always has; the deferred
	// identity must not turn that into repeated full inventories.
	if inventories, _, reads := counts(); inventories != settled+1 || reads < 2 {
		t.Fatalf("live retry: inventories %d -> %d, live reads %d", settled, inventories, reads)
	}
	if _, ready := m.ReadyInstances(); ready {
		t.Fatal("source with a deferred identity reported complete history")
	}
}

// gatedFeed connects only once the test opens its gate, so the catch-up each
// connection requests happens at a known point.
type gatedFeed struct {
	*fakeFeed
	gate <-chan struct{}
}

func (g gatedFeed) WatchHistory(ctx context.Context, connected func(), change func(platforms.HistoryChange)) error {
	select {
	case <-g.gate:
	case <-ctx.Done():
		return ctx.Err()
	}
	return g.fakeFeed.WatchHistory(ctx, connected, change)
}
