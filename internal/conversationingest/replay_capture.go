package conversationingest

import (
	"context"
	"time"

	"github.com/ocman/ocman/internal/rawhistory"
	"github.com/ocman/ocman/internal/statev2"
)

const (
	replayPendingPrefix = "replay-pending/"
	// replayInterval bounds how often one session's complete source is
	// compressed and stored. Capture cost grows with the whole transcript.
	replayInterval      = 5 * time.Minute
	replayCheckInterval = time.Minute
)

// replayState is one session's capture throttle. Zero times are always due.
type replayState struct {
	captured  time.Time
	requested time.Time // last import requested for the pending capture
	pending   bool      // mirrors the persisted marker
}

// replayCapture decides whether the next source read captures replay input. A
// nil deferral means it does.
func (w *sourceWorker) replayCapture(ctx context.Context, id string) (context.Context, *rawhistory.Deferral) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if s := w.replays[id]; s == nil || w.module.now().Sub(s.captured) >= replayInterval {
		return rawhistory.WithCapture(ctx), nil
	}
	deferral := &rawhistory.Deferral{}
	return rawhistory.WithDeferredCapture(ctx, deferral), deferral
}

// replayFor requires w.mu.
func (w *sourceWorker) replayFor(id string) *replayState {
	if w.replays == nil {
		w.replays = map[string]*replayState{}
	}
	s := w.replays[id]
	if s == nil {
		s = &replayState{}
		w.replays[id] = s
	}
	return s
}

func (w *sourceWorker) restorePendingReplay(id string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.replayFor(id).pending = true
}

func (w *sourceWorker) replayPending(id string) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	s := w.replays[id]
	return s != nil && s.pending
}

// markReplayPending writes once per skipped interval, not once per import.
func (w *sourceWorker) markReplayPending(ctx context.Context, id string) error {
	if w.replayPending(id) {
		return nil
	}
	if err := w.module.deps.Store.SetSourceState(ctx, w.instance.ID, replayPendingPrefix+id, "1"); err != nil {
		return err
	}
	w.restorePendingReplay(id)
	return nil
}

// saveReplay stores a capture whose content was already committed.
func (w *sourceWorker) saveReplay(ctx context.Context, key statev2.Key, archive *rawhistory.Snapshot, deferral *rawhistory.Deferral) error {
	if deferral != nil {
		return nil
	}
	if err := w.module.deps.Store.SaveRawReplay(ctx, key, archive); err != nil {
		return err
	}
	return w.replayCaptured(ctx, key.SessionID, archive != nil)
}

// replayCaptured settles a read that was allowed to capture. A source without
// replay input, or one past the replay window, starts no throttle interval.
func (w *sourceWorker) replayCaptured(ctx context.Context, id string, captured bool) error {
	if !captured {
		return w.forgetReplay(ctx, id)
	}
	if err := w.clearPendingReplay(ctx, id); err != nil {
		return err
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	*w.replayFor(id) = replayState{captured: w.module.now()}
	return nil
}

func (w *sourceWorker) forgetReplay(ctx context.Context, id string) error {
	if err := w.clearPendingReplay(ctx, id); err != nil {
		return err
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	delete(w.replays, id)
	return nil
}

func (w *sourceWorker) clearPendingReplay(ctx context.Context, id string) error {
	if !w.replayPending(id) {
		return nil
	}
	return w.module.deps.Store.SetSourceState(ctx, w.instance.ID, replayPendingPrefix+id, "")
}

// dueReplays claims the sessions whose skipped capture is due and drops
// finished throttle intervals. An import that fails is requested again after
// another interval.
func (w *sourceWorker) dueReplays(now time.Time) []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	var due []string
	for id, s := range w.replays {
		switch {
		case now.Sub(s.captured) < replayInterval:
		case !s.pending:
			delete(w.replays, id)
		case now.Sub(s.requested) >= replayInterval:
			s.requested = now
			due = append(due, id)
		}
	}
	return due
}

// requestDueReplays queues ordinary imports, which capture inline once the
// interval has passed. The source needs no further change of its own.
func (m *Module) requestDueReplays(context.Context) {
	now := m.now()
	for _, w := range m.workers {
		for _, id := range w.dueReplays(now) {
			m.Observe(w.source.AdapterID, id)
		}
	}
}
