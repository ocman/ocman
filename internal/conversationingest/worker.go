package conversationingest

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/statev2"
	"github.com/ocman/ocman/internal/tasksvc"
)

const (
	versionKey    = "version/"
	verifiedAtKey = "verified-at"
)

type sourceWorker struct {
	module    *Module
	source    Source
	instance  statev2.Instance
	wake      chan struct{}
	reconnect chan struct{} // explicit demand only; ordinary hints cannot bypass backoff
	mu        sync.Mutex
	dirty     map[string]bool
	priority  map[string]bool // requested conversation reads, served before backfill
	explicit  bool            // a forced request arrived since the journal loop last woke
	// identityDeferrals counts identities the last feed catch-up deferred while
	// their creation was in progress; deferredRetry schedules the catch-up that
	// settles them and lasting session failures, instead of the failure retry
	// re-reading the inventory.
	identityDeferrals int
	deferredRetry     retryBackoff
	// sessionRetries is the backoff of each feed session whose last read failed.
	// Its change and invalidation stay queued meanwhile; see feed_retry.go.
	sessionRetries map[string]retryBackoff
	// versions holds the source version hint of each stored session. It is
	// persisted, so a restart reads only sessions that changed meanwhile.
	versions      map[string]string
	last          tasksvc.Progress // progress of the most recent pass, for failure receipts
	loaded        bool
	initialImport string
	verifiedAt    time.Time
	// scanProgress tracks completed reads in a source-wide scan until it finishes.
	// Ordinary commits and version hints are durable; this scan state is not.
	scanProgress map[string]string
	repairing    bool
	drift        driftState // see drift.go
	verifying    bool       // the current import belongs to a verification pass
	lastFailure  string
	// failing maps each session whose last read failed to its error. It is
	// independent of version hints, which a failure clears to force a retry,
	// so retries of known failures do not record a new task each poll.
	failing map[string]string
	// reported is the last pass error reported, so a persistent failure is
	// reported once rather than on every poll.
	reported string
	// feed is set for sources with a durable change feed; see feed.go.
	feed      platforms.HistoryFeed
	feedState feedState
	// journaled sources follow hook records (journal_mode.go). Full
	// verification is then a manual repair, never a periodic pass.
	journaled bool
	// replays throttles raw replay capture per session, guarded by mu.
	replays map[string]*replayState
}

// pass is one planned scan of a source: the sessions to read and the stored
// sessions the source no longer lists.
type pass struct {
	verify         bool
	full           bool // explicit source-wide repair bypasses transcript cursors
	background     bool // historical work shares the module's resource budget
	routine        bool // one already stored session; suppress routine task records
	reads          []db.HistoryEntry
	deletions      []statev2.Session
	skipped        int64
	deferred       int               // unresolved creation identities; never authorize absence markers
	absenceTickets map[string]uint64 // captured before the inventory proving absence
	checkpoint     map[string]string // completed reads in the current source-wide scan
	resuming       bool
	dirty          map[string]bool // detached invalidations, consumed only after a successful read
}

func (w *sourceWorker) run(ctx context.Context) {
	if feed, ok := w.source.Reader.(platforms.HistoryFeed); ok && feedSupported(ctx, feed) {
		w.feed = feed
		w.runFeed(ctx)
		return
	}
	if dir := journalDir(w.source.Reader); dir != "" {
		w.runJournal(ctx, dir)
		return
	}
	ticker := time.NewTicker(w.module.deps.PollInterval)
	defer ticker.Stop()
	w.sweep(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			_ = w.sweepInventory(ctx)
			continue
		case <-w.wake:
			if !w.hasPriority() {
				timer := time.NewTimer(w.module.deps.Debounce)
				select {
				case <-ctx.Done():
					timer.Stop()
					return
				case <-timer.C:
				}
			}
		}
		w.sweep(ctx)
	}
}

func (w *sourceWorker) hasPriority() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return len(w.priority) > 0
}

func (w *sourceWorker) sweep(ctx context.Context) { _ = w.sweepChecked(ctx) }

func (w *sourceWorker) sweepChecked(ctx context.Context) error {
	return w.sweepWithInventory(ctx, false)
}

func (w *sourceWorker) sweepInventory(ctx context.Context) error {
	return w.sweepWithInventory(ctx, true)
}

func (w *sourceWorker) sweepWithInventory(ctx context.Context, inventory bool) error {
	w.readiness(false)
	w.last = tasksvc.Progress{}
	w.mu.Lock()
	dirty := w.dirty
	w.dirty = map[string]bool{}
	w.mu.Unlock()
	var err error
	_, sourceWide := dirty[""]
	if !inventory && w.loaded && w.initialImport != "pending" && len(dirty) > 0 && !sourceWide && !w.repairing && (w.journaled || time.Since(w.verifiedAt) < w.module.deps.VerifyInterval) {
		err = w.runTargetedPass(ctx, dirty)
	} else {
		err = w.runPass(ctx, dirty)
	}
	complete := err == nil && ctx.Err() == nil && w.last.Counters["deferred"] == 0 && w.last.Counters["usage-mismatch"] == 0
	if complete {
		err = w.completeInitialImport(ctx)
	}
	w.readiness(complete && err == nil)
	if ctx.Err() == nil {
		w.reportPass(err)
	}
	if err != nil {
		// Keep explicit invalidations for the next poll, without a busy loop.
		w.mu.Lock()
		for id := range dirty {
			if id != "" { // source-wide demand is tracked by repairing
				w.dirty[id] = true
			}
		}
		w.mu.Unlock()
	}
	return err
}

func (w *sourceWorker) reportPass(err error) {
	if err == nil {
		w.reported = ""
		return
	}
	if err.Error() != w.reported {
		w.reported = err.Error()
		w.module.report(w.source.AdapterID, w.instance.ID, "", err)
	}
}

// prepare resolves the source identity and compares its inventory with the
// stored sessions. A normal pass reads only invalidated, new or changed
// sessions. A verify pass rereads everything to measure missed changes.
func (w *sourceWorker) prepare(ctx context.Context, dirty map[string]bool) (pass, error) {
	var p pass
	if dirty[""] {
		w.repairing = true
		w.scanProgress = nil
	}
	p.full = w.repairing
	deps := w.module.deps
	if err := w.ensureInstance(ctx); err != nil {
		return p, err
	}
	p.absenceTickets = w.module.readTickets(w.source.AdapterID)
	known, err := deps.Store.Sessions(ctx, w.instance.ID)
	if err != nil {
		return p, err
	}
	entries, deferred, err := w.passInventory(ctx, known, p.absenceTickets, dirty[""])
	if err != nil {
		return p, err
	}
	p.deferred = deferred
	present := map[string]bool{}
	for _, entry := range entries {
		if entry.ID == "" || present[entry.ID] {
			return p, fmt.Errorf("history inventory contains an empty or duplicate identity")
		}
		present[entry.ID] = true
	}
	for id := range w.failing {
		if deferred == 0 && !present[id] {
			delete(w.failing, id)
		}
	}
	deleted := map[string]bool{}
	refresh := conversationRefreshes(known)
	existing := map[string]bool{}
	for _, session := range known {
		existing[session.SessionID] = !session.SourceDeleted
		if session.SourceDeleted {
			deleted[session.SessionID] = true
		} else if deferred == 0 && !present[session.SessionID] {
			p.deletions = append(p.deletions, session)
		}
	}
	p.verify = deferred == 0 && !w.journaled && time.Since(w.verifiedAt) >= deps.VerifyInterval
	if p.verify || p.full {
		p.resuming = w.scanProgress != nil
		if w.scanProgress == nil {
			w.scanProgress = make(map[string]string, len(entries))
		}
		p.checkpoint = w.scanProgress
		p.dirty = dirty
	}
	for _, entry := range entries {
		version, seen := w.versions[entry.ID]
		_, touched := dirty[entry.ID]
		checked, done := p.checkpoint[entry.ID]
		if touched || refresh[entry.ID] || !seen || version != entry.Version || deleted[entry.ID] ||
			p.checkpoint != nil && (!done || checked != entry.Version) {
			p.reads = append(p.reads, entry)
		} else {
			p.skipped++
		}
	}
	p.routine = !p.verify && len(p.reads) == 1 && len(p.deletions) == 0 && existing[p.reads[0].ID]
	if deferred == 0 {
		for id, ticket := range p.absenceTickets {
			if !present[id] && !existing[id] {
				if err := w.resolveMissingState(ctx, id, ticket, statev2.Session{}); err != nil {
					return p, err
				}
			}
		}
	}
	return p, nil
}

// ensureInstance resolves the physical source and registers it once. A source
// whose identity changes is a configuration change, never a rebinding.
func (w *sourceWorker) ensureInstance(ctx context.Context) error {
	deps := w.module.deps
	identityCtx, stopIdentity := context.WithTimeout(ctx, deps.ReadTimeout)
	identity, err := w.source.Reader.HistoryIdentity(identityCtx)
	stopIdentity()
	if err != nil {
		return fmt.Errorf("identifying history source: %w", err)
	}
	if w.instance.ID != "" && (identity.Platform != w.instance.Platform || identity.SourceKey != w.instance.SourceKey) {
		return statev2.ErrIdentityConflict
	}
	if w.instance.ID == "" {
		instance := statev2.Instance{ID: instanceID(deps.OwnerID, identity), OwnerID: deps.OwnerID,
			Platform: identity.Platform, SourceKey: identity.SourceKey, Name: identity.Name}
		if err := deps.Store.RegisterInstance(ctx, instance); err != nil {
			return err
		}
		w.instance = instance
		w.module.setInstance(w.source.AdapterID, instance.ID)
		if binder, ok := w.source.Reader.(platforms.HistoryStateBinder); ok {
			binder.BindHistoryState(instanceStateStore{store: deps.Store, instanceID: instance.ID})
		}
	}
	return w.load(ctx)
}

type instanceStateStore struct {
	store      *statev2.DB
	instanceID string
}

func (s instanceStateStore) Get(ctx context.Context, key string) (string, error) {
	return s.store.SourceValue(ctx, s.instanceID, key)
}

func (s instanceStateStore) Set(ctx context.Context, key, value string) error {
	return s.store.SetSourceState(ctx, s.instanceID, key, value)
}

// load reads persisted hints once per worker. A source without a recorded
// verification starts its verification interval now, after its first import.
func (w *sourceWorker) load(ctx context.Context) error {
	if w.loaded {
		return nil
	}
	saved, err := w.module.deps.Store.SourceState(ctx, w.instance.ID)
	if err != nil {
		return err
	}
	if err := w.prepareInitialImport(ctx, saved); err != nil {
		return err
	}
	for key, value := range saved {
		if id, ok := strings.CutPrefix(key, versionKey); ok {
			w.versions[id] = value
		}
		if id, ok := strings.CutPrefix(key, replayPendingPrefix); ok {
			w.restorePendingReplay(id)
		}
	}
	w.drift = loadDrift(saved)
	if ms, err := strconv.ParseInt(saved[verifiedAtKey], 10, 64); err == nil {
		w.verifiedAt = time.UnixMilli(ms)
	} else if err := w.markVerified(ctx); err != nil {
		return err
	}
	w.loaded = true
	return nil
}

func (w *sourceWorker) markVerified(ctx context.Context) error {
	now := time.Now()
	if err := w.module.deps.Store.SetSourceState(ctx, w.instance.ID, verifiedAtKey, strconv.FormatInt(now.UnixMilli(), 10)); err != nil {
		return err
	}
	w.verifiedAt = now
	return nil
}

func (w *sourceWorker) forget(ctx context.Context, id string) {
	delete(w.versions, id)
	// Best effort: a stale hint is only cleared to force a reread, and the
	// failure that led here is already reported.
	_ = w.module.deps.Store.SetSourceState(ctx, w.instance.ID, versionKey+id, "")
}

func snapshotStream(id string) string { return "history/snapshot-v1/" + id }

const snapshotAttempts = 3

// snapshot retries a session that changed while it was being read. A live
// session is written continuously, so one unlucky read is not a failure.
func (w *sourceWorker) snapshot(ctx context.Context, id string) (*db.HistorySnapshot, error) {
	for attempt := 1; ; attempt++ {
		readCtx, cancel := context.WithTimeout(ctx, w.module.deps.ReadTimeout)
		snapshot, err := w.source.Reader.HistorySnapshot(readCtx, id)
		cancel()
		if !errors.Is(err, db.ErrHistoryChanged) || attempt == snapshotAttempts {
			return snapshot, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(time.Duration(attempt) * 100 * time.Millisecond):
		}
	}
}

func (w *sourceWorker) markDeleted(ctx context.Context, session statev2.Session) error {
	store := w.module.deps.Store
	cursor, err := store.Checkpoint(ctx, session.InstanceID, snapshotStream(session.SessionID))
	if err != nil {
		return err
	}
	session.SourceDeleted = true
	_, err = store.Commit(ctx, statev2.Batch{Session: session, ExpectedRevision: session.Revision,
		Checkpoint: &statev2.CheckpointUpdate{Stream: snapshotStream(session.SessionID), ExpectedCursor: cursor, Cursor: "deleted:" + cursor}})
	return err
}
