package conversationingest

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/ocman/ocman/internal/historyjournal"
	"github.com/ocman/ocman/internal/module"
	"github.com/ocman/ocman/internal/platforms"
)

const (
	// journalCheck is how often the journal directory is checked for new
	// records: one directory read and a stat per segment, no source reads.
	journalCheck = 500 * time.Millisecond
	journalPrune = time.Hour
	// journalIdle keeps fully consumed segments this long, so another ocman
	// store on the machine that reads the same journal can consume them too.
	journalIdle = 7 * 24 * time.Hour
)

func journalDir(reader platforms.HistoryReader) string {
	if j, ok := reader.(platforms.HistoryJournal); ok {
		return j.HistoryJournalDir()
	}
	return ""
}

// runJournal keeps a source current from its hook journal. Startup compares
// the source's cheap version hints once, which also covers anything changed
// while ocman (or a hook) was not running. Afterwards only journal records
// trigger reads, each refreshing its session; there is no periodic polling.
func (w *sourceWorker) runJournal(ctx context.Context, dir string) {
	pruneName := "history-journal-prune." + w.source.AdapterID
	defer module.StopSchedule(ctx, pruneName)
	w.journaled = true
	consumer := &journalConsumer{store: w.module.deps.Store, dir: dir, refresh: w.refreshJournal, pruneIdle: journalIdle,
		onGap: func(string) { w.module.Notify(w.source.AdapterID, "") }}
	if reader, ok := w.source.Reader.(platforms.HistoryJournalReader); ok {
		consumer.read = reader.HistoryJournalEntries
	}
	sizes := map[string]int64{}
	// Readiness expires after two poll intervals, so check at least that often.
	check := time.NewTicker(min(journalCheck, w.module.deps.PollInterval))
	defer check.Stop()
	prune := time.NewTicker(journalPrune)
	defer prune.Stop()
	sweep, drain := true, true
	var retry retryBackoff
	for {
		if (sweep || drain) && retry.due() {
			var err error
			if sweep {
				err = w.sweepChecked(ctx)
				if w.last.Counters["deferred"] > 0 {
					err = errDeferred
				}
				if err == nil {
					sweep = false
				}
			}
			if err == nil && drain && w.instance.ID != "" {
				consumer.instanceID = w.instance.ID
				_, err = consumer.drain(ctx)
			}
			if err != nil {
				w.readiness(false)
				var translation *journalTranslationError
				if !sweep && !errors.As(err, &translation) {
					_ = w.recordFailure(ctx, err, w.last)
				}
				retry.fail()
			} else {
				drain = false
				w.lastFailure = ""
				retry = retryBackoff{}
				w.readiness(true)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-w.awaitChoice:
			w.finalizeAfterChoice(ctx)
		case <-check.C:
			grew, err := journalGrew(dir, sizes)
			if err != nil {
				w.readiness(false)
				_ = w.recordFailure(ctx, err, w.last)
				drain = true
				if retry.due() {
					retry.fail()
				}
				continue
			}
			drain = drain || grew
			if !drain && !sweep && w.lastFailure == "" {
				w.readiness(true) // current: nothing new was recorded
			}
		case <-prune.C:
			if w.instance.ID != "" {
				consumer.instanceID = w.instance.ID
				_ = module.RunScheduled(ctx, module.Schedule{Name: pruneName, Title: "Prune consumed history journal segments", Scope: w.source.AdapterID, Interval: journalPrune}, consumer.prune)
			}
		case <-w.wake:
			pending, explicit := w.journalHints()
			if !pending {
				continue
			}
			sweep, drain = true, true
			// Explicit repairs and waiting reads bypass a failure's cooldown;
			// live activity hints wait for it, as with feeds.
			if explicit {
				retry = retryBackoff{}
			}
		}
	}
}

// journalHints drops activity hints for sessions this journal never stored.
// Hook records already announce new sessions, while hints without a platform
// reach every source and would otherwise inventory all transcripts per token.
// It reports whether any demand remains and whether a forced request arrived.
func (w *sourceWorker) journalHints() (pending, explicit bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	explicit, w.explicit = w.explicit, false
	for id, force := range w.dirty {
		if !force && id != "" && w.loaded {
			if _, known := w.versions[id]; !known {
				delete(w.dirty, id)
			}
		}
	}
	return len(w.dirty) > 0, explicit
}

// journalGrew reports whether any segment changed size since the last check.
func journalGrew(dir string, sizes map[string]int64) (bool, error) {
	segments, err := historyjournal.Segments(dir)
	if err != nil {
		return false, fmt.Errorf("listing history journal: %w", err)
	}
	grew := false
	seen := map[string]bool{}
	for _, segment := range segments {
		seen[segment] = true
		info, err := os.Stat(filepath.Join(dir, segment))
		if err != nil {
			return false, fmt.Errorf("checking history journal segment %s: %w", segment, err)
		}
		if sizes[segment] != info.Size() {
			sizes[segment] = info.Size()
			grew = true
		}
	}
	for segment := range sizes {
		if !seen[segment] {
			delete(sizes, segment)
		}
	}
	return grew, nil
}

// runPass owns translation receipts. Wrapping for segment context must not
// create a second signature that alternates with it on every retry.
type journalTranslationError struct{ error }

func (e *journalTranslationError) Unwrap() error { return e.error }

// refreshJournal rereads the sessions named by hooks, including changed
// subagent transcripts. The source transcript remains the durable content.
func (w *sourceWorker) refreshJournal(ctx context.Context, records []historyjournal.Record) error {
	dirty := map[string]bool{}
	discover := false
	for _, rec := range records {
		dirty[rec.Session] = false
		if rec.Type == "SubagentStop" || rec.Session == "" {
			discover = true
		}
	}
	var err error
	if discover {
		// Discover newly created children through inventory hints without
		// forcing a full repair of every unrelated transcript.
		err = w.discoverJournal(ctx, dirty)
	} else {
		err = w.runTargetedPass(ctx, dirty)
	}
	if err == nil && w.last.Counters["deferred"] > 0 {
		err = errDeferred
	}
	if err != nil {
		return &journalTranslationError{err}
	}
	return nil
}
