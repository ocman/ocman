package conversationingest

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"sync"
	"time"

	log "github.com/sirupsen/logrus"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/statev2"
	"github.com/ocman/ocman/internal/telemetry"
)

const (
	sequencePrefix = "seq/"
	feedDebounce   = 100 * time.Millisecond
	// A catch-up deferred only by creations in progress, or needed only to
	// settle sessions that keep failing, retries on this schedule, checked every
	// poll interval. Creations normally settle in seconds and their later events
	// arrive live; the owning adapter stops deferring creations stuck configuring
	// for a day, without failing them.
	deferredCatchUpFirst = 30 * time.Second
	deferredCatchUpLimit = 15 * time.Minute
)

// feedState is filled by the watch goroutine and drained by the worker.
type feedState struct {
	mu         sync.Mutex
	pending    map[string]*platforms.HistoryChange
	catchUp    bool
	connected  bool
	messageIDs map[string]map[string]bool
	ids        int
	overflow   bool
}

func feedSupported(ctx context.Context, feed platforms.HistoryFeed) bool {
	_, err := feed.HistorySequences(ctx)
	return !errors.Is(err, platforms.ErrUnsupported)
}

// runFeed keeps a feed source current without polling its content. Live
// changes read only the messages they name. Each (re)connection triggers a
// catch-up that compares the source's per-session event sequences with the
// sequences already applied, so downtime costs one read per changed session.
// Only while the feed is down does the cheap sequence comparison repeat.
func (w *sourceWorker) runFeed(ctx context.Context) {
	w.feedState = feedState{pending: map[string]*platforms.HistoryChange{}, catchUp: true}
	var watcher sync.WaitGroup
	watcher.Go(func() { w.watchFeed(ctx) })
	defer watcher.Wait()
	ticker := time.NewTicker(w.module.deps.PollInterval)
	defer ticker.Stop()
	var retry retryBackoff // the source as a whole; sessions back off separately
	if !w.drainFeed(ctx) {
		retry.fail()
	}
	for {
		var retryC <-chan time.Time
		var retryTimer *time.Timer
		next := retry.next
		if next.IsZero() {
			next = w.nextSessionRetry()
		}
		if !next.IsZero() {
			retryTimer = time.NewTimer(max(0, time.Until(next)))
			retryC = retryTimer.C
		}
		select {
		case <-ctx.Done():
			if retryTimer != nil {
				retryTimer.Stop()
			}
			return
		case <-retryC:
		case <-ticker.C:
			w.feedTick()
		case <-w.wake:
			// Live changes are cheap targeted reads; bypass debounce when a
			// foreground conversation read is waiting in priority.
			if !w.hasPriority() {
				timer := time.NewTimer(min(w.module.deps.Debounce, feedDebounce))
				select {
				case <-ctx.Done():
					timer.Stop()
					if retryTimer != nil {
						retryTimer.Stop()
					}
					return
				case <-timer.C:
				}
			}
		}
		if retryTimer != nil {
			retryTimer.Stop()
		}
		w.serveFeedPriority(ctx, retry)
		if !retry.due() {
			continue
		}
		if w.drainFeed(ctx) {
			retry = retryBackoff{}
		} else {
			retry.fail()
		}
	}
}

// feedTick runs every poll interval. A connected, current feed reads nothing;
// a disconnected one, or one whose deferred catch-up is due, catches up.
func (w *sourceWorker) feedTick() {
	pending := !w.deferredRetry.next.IsZero()
	w.feedState.mu.Lock()
	disconnected := !w.feedState.connected
	w.feedState.catchUp = w.feedState.catchUp || disconnected || pending && w.deferredRetry.due()
	w.feedState.mu.Unlock()
	if !disconnected && !pending && w.lastFailure == "" {
		w.readiness(true) // live and current: nothing to read
	}
}

func (w *sourceWorker) watchFeed(ctx context.Context) {
	var retry reconnectBackoff
	for ctx.Err() == nil {
		// Demand already satisfied by this attempt must not shorten its retry.
		select {
		case <-w.reconnect:
		default:
		}
		var connectedAt time.Time // guarded by feedState.mu with connection state
		finish := telemetry.ConversationWork(ctx, telemetry.ConversationWatch)
		err := w.feed.WatchHistory(ctx, func() {
			w.feedState.mu.Lock()
			connectedAt = time.Now()
			w.feedState.connected, w.feedState.catchUp = true, true
			w.feedState.mu.Unlock()
			w.signal()
		}, w.enqueue)
		finish(err, 1)
		w.feedState.mu.Lock()
		w.feedState.connected = false
		var uptime time.Duration
		if !connectedAt.IsZero() {
			uptime = time.Since(connectedAt)
		}
		w.feedState.mu.Unlock()
		if ctx.Err() != nil {
			return
		}
		log.WithError(err).WithField("platform", w.source.AdapterID).Debug("conversation history feed disconnected; reconnecting")
		if !waitReconnect(ctx, w.reconnect, retry.after(uptime)) {
			return
		}
	}
}

// enqueue merges changes per session; the latest sequence wins.
func (w *sourceWorker) enqueue(c platforms.HistoryChange) {
	w.feedState.mu.Lock()
	defer w.feedState.mu.Unlock()
	w.merge(c)
	w.signal()
}

// merge requires feedState.mu.
func (w *sourceWorker) merge(c platforms.HistoryChange) {
	if w.feedState.overflow {
		return
	}
	merged := w.feedState.pending[c.SessionID]
	if merged == nil {
		merged = &platforms.HistoryChange{SessionID: c.SessionID}
		w.feedState.pending[c.SessionID] = merged
	}
	merged.Seq = max(merged.Seq, c.Seq)
	merged.Resync = merged.Resync || c.Resync
	merged.Deleted = merged.Deleted || c.Deleted
	if w.feedState.messageIDs == nil {
		w.feedState.messageIDs = map[string]map[string]bool{}
	}
	seen := w.feedState.messageIDs[c.SessionID]
	if seen == nil {
		seen = map[string]bool{}
		w.feedState.messageIDs[c.SessionID] = seen
	}
	for _, id := range c.MessageIDs {
		if !seen[id] {
			seen[id] = true
			merged.MessageIDs = append(merged.MessageIDs, id)
			w.feedState.ids++
		}
		if w.feedState.ids > 16384 {
			break
		}
	}
	if len(w.feedState.pending) > 4096 || w.feedState.ids > 16384 {
		clear(w.feedState.pending)
		clear(w.feedState.messageIDs)
		w.feedState.ids = 0
		w.feedState.overflow, w.feedState.catchUp = true, true
	}
}

func (w *sourceWorker) signal() {
	select {
	case w.wake <- struct{}{}:
	default:
	}
}

// drainFeed applies the queued changes. It returns false when the source as a
// whole failed, which the caller retries with a full catch-up. A failure of
// individual sessions keeps only their changes queued; see feed_retry.go.
func (w *sourceWorker) drainFeed(ctx context.Context) bool {
	finish := telemetry.ConversationWork(ctx, telemetry.ConversationDrain)
	w.feedState.mu.Lock()
	catchUp, pending := w.feedState.catchUp, w.feedState.pending
	w.feedState.catchUp, w.feedState.pending = false, map[string]*platforms.HistoryChange{}
	w.feedState.messageIDs, w.feedState.ids, w.feedState.overflow = nil, 0, false
	w.feedState.mu.Unlock()
	w.mu.Lock()
	dirty := w.dirty
	w.dirty = map[string]bool{}
	w.mu.Unlock()
	items := int64(len(pending) + len(dirty))
	w.last.Counters = nil
	previous, causes := w.lastFailure, maps.Clone(w.failing)
	err := w.ensureInstance(ctx)
	defer func() { finish(err, items) }()
	catchingUp := err == nil && (catchUp || dirty[""])
	if catchingUp {
		w.identityDeferrals = 0
		w.readiness(false)
		// Catch-up inventories the whole source before its first backfill
		// yield. Serve queued reads first when they can look up a single
		// sequence without doing their own full sequence scan.
		if _, targeted := w.feed.(platforms.HistorySequenceReader); targeted {
			w.serveFeedRequests(ctx, pending, dirty)
		}
		err = w.catchUpFeed(ctx, dirty, pending)
	} else if err == nil {
		// Requested reads bypass session backoff, including when all that is
		// queued belongs to sessions applyChanges skips.
		w.serveFeedRequests(ctx, pending, dirty)
	}
	sourceOK := err == nil || sessionConfined(err)
	if sourceOK {
		delete(dirty, "") // the catch-up satisfied any source-wide repair
		err = errors.Join(err, w.applyChanges(ctx, pending, dirty))
		w.pruneSessionRetries(pending, dirty)
	}
	behind := len(w.sessionRetries) > 0
	if err == nil && !behind && w.identityDeferrals == 0 {
		err = w.completeInitialImport(ctx)
		sourceOK = err == nil
	}
	if ctx.Err() != nil {
		return true
	}
	w.requeue(pending, dirty, !sourceOK)
	switch {
	case !sourceOK:
		w.readiness(false)
		_ = w.recordFailure(ctx, err, w.last)
		return false
	case err != nil || behind:
		w.readiness(false)
		// Identities whose creation is in progress, and sessions that keep
		// failing, wait for a catch-up on a slow schedule: only an inventory can
		// settle an identity the source turns out not to have. Repeating it with
		// the failure backoff would scan the whole source twice a minute.
		if catchingUp || w.deferredRetry.next.IsZero() {
			w.deferredRetry.failWithin(deferredCatchUpFirst, deferredCatchUpLimit)
		}
		if behind && previous != "" && !w.newSessionFailure(causes) {
			w.lastFailure = previous // retries of known failures record nothing
		} else {
			_ = w.recordFailure(ctx, err, w.last)
		}
	default:
		w.lastFailure = ""
		if w.identityDeferrals == 0 {
			w.deferredRetry = retryBackoff{}
			// The last catch-up compared every session, and those it or a live
			// change left behind have now been applied.
			if catchingUp || previous != "" {
				w.readiness(true)
			}
		}
	}
	return true
}

// catchUpFeed reads only sessions whose durable sequence differs from the one
// already applied, plus sessions the source no longer lists (retained as
// deleted). The inventory is a list of identities, not conversation content.
func (w *sourceWorker) catchUpFeed(ctx context.Context, dirty map[string]bool, pending map[string]*platforms.HistoryChange) error {
	store := w.module.deps.Store
	tickets := w.module.readTickets(w.source.AdapterID)
	known, err := store.Sessions(ctx, w.instance.ID)
	if err != nil {
		return err
	}
	readCtx, cancel := context.WithTimeout(ctx, w.module.deps.InventoryTimeout)
	sequences, err := w.feed.HistorySequences(readCtx)
	cancel()
	sequenceDeferred, err := inventoryDeferrals(err)
	if err != nil {
		return fmt.Errorf("listing history sequences: %w", err)
	}
	inventory, deferred, err := w.inventory(ctx)
	if err != nil {
		return err
	}
	applied, err := store.Checkpoints(ctx, w.instance.ID, sequencePrefix)
	if err != nil {
		return err
	}
	receipts, err := store.SourceState(ctx, w.instance.ID)
	if err != nil {
		return err
	}
	stored := map[string]statev2.Session{}
	for _, s := range known {
		stored[s.SessionID] = s
	}
	p := pass{deferred: max(sequenceDeferred, deferred), absenceTickets: tickets}
	w.identityDeferrals = p.deferred
	present := map[string]bool{}
	for _, entry := range inventory {
		if entry.ID == "" || present[entry.ID] {
			return errors.New("history inventory contains an empty or duplicate identity")
		}
		present[entry.ID] = true
		seq, ok := sequences[entry.ID]
		version := db.SequenceVersion(seq, ok)
		s, have := stored[entry.ID]
		if have && !s.SourceDeleted && s.ReadFormat == statev2.ConversationReadFormat && applied[entry.ID] == version && receipts["read-ready/"+entry.ID] == version {
			p.skipped++
			continue
		}
		p.reads = append(p.reads, db.HistoryEntry{ID: entry.ID, Version: version})
	}
	for _, s := range known {
		if p.deferred == 0 && !s.SourceDeleted && !present[s.SessionID] {
			p.deletions = append(p.deletions, s)
		}
	}
	for id := range w.failing {
		if p.deferred == 0 && !present[id] {
			delete(w.failing, id)
		}
	}
	retries := w.sessionRetries
	w.sessionRetries = nil // the inventory settles every retry but the failures below
	var passErr error
	if len(p.reads) > 0 || len(p.deletions) > 0 || p.deferred > 0 {
		passErr = w.requireComplete(w.runPrepared(ctx, p))
	}
	if p.deferred == 0 {
		for id, change := range pending {
			if !present[id] && !change.Deleted {
				if _, ok := tickets[id]; !ok {
					tickets[id] = 0
				}
				delete(pending, id)
			}
		}
		for id := range dirty {
			if id != "" && !present[id] {
				if _, ok := tickets[id]; !ok {
					tickets[id] = 0 // include unticketed repair hints
				}
				delete(dirty, id)
			}
		}
		w.resolveAbsent(ctx, present, tickets, stored)
	}
	if sessionConfined(passErr) {
		// Every other listed session was compared and read, so the failed ones
		// retry alone. The feed does not replay what this read was to recover, so
		// force a full read: a later event names only its own messages.
		for _, entry := range p.reads {
			if _, failed := w.failing[entry.ID]; !failed {
				continue
			}
			dirty[entry.ID] = true
			w.backOffSession(entry.ID, retries[entry.ID])
		}
	}
	return passErr
}
