package conversationingest

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"time"

	log "github.com/sirupsen/logrus"
)

const (
	verifyDriftKey = "verify-drift"
	driftExamples  = 5
)

// driftEntry is one session that drifted in the last completed verification.
type driftEntry struct {
	Version string `json:"version"`
	Passes  int    `json:"passes"` // consecutive passes, including that one
}

// driftRecord persists under verifyDriftKey. Drift found by an unfinished pass
// is kept apart: its content is already repaired, so a resumed pass sees a match.
type driftRecord struct {
	Previous map[string]driftEntry `json:"previous,omitempty"`
	Current  map[string]string     `json:"current,omitempty"` // session ID to version
}

// driftState spans every run of one verification pass, until it completes.
type driftState struct {
	driftRecord
	matched map[string]bool // not persisted; a restart rereads every session
	unsaved bool
}

// loadDrift treats missing or unreadable data as no previous record.
func loadDrift(saved string) driftState {
	var record driftRecord
	if json.Unmarshal([]byte(saved), &record) != nil {
		record = driftRecord{}
	}
	return driftState{driftRecord: record}
}

// note remembers a classified session. Drift wins over a match, because a
// resumed pass can reread a session it already repaired.
func (d *driftState) note(outcome, sessionID, version string) {
	switch outcome {
	case "drifted":
		if d.Current == nil {
			d.Current = map[string]string{}
		}
		d.Current[sessionID] = version
		d.unsaved = true
		delete(d.matched, sessionID)
	case "matched":
		if _, drifted := d.Current[sessionID]; drifted {
			return
		}
		if d.matched == nil {
			d.matched = map[string]bool{}
		}
		d.matched[sessionID] = true
	}
}

// next returns the record replacing Previous and the sessions that repeated.
func (d *driftState) next() (map[string]driftEntry, []string) {
	entries := make(map[string]driftEntry, len(d.Current))
	var repeated []string
	for id, version := range d.Current {
		entry := driftEntry{Version: version, Passes: 1}
		if before, ok := d.Previous[id]; ok && before.Version == version {
			entry.Passes = before.Passes + 1
			repeated = append(repeated, id)
		}
		entries[id] = entry
	}
	slices.Sort(repeated)
	return entries, repeated
}

func (w *sourceWorker) saveDrift(ctx context.Context, record driftRecord) error {
	raw, err := json.Marshal(record)
	if err != nil {
		return err
	}
	if err := w.module.deps.Store.SetSourceState(ctx, w.instance.ID, verifyDriftKey, string(raw)); err != nil {
		return fmt.Errorf("saving history drift record: %w", err)
	}
	return nil
}

// keepUnfinishedDrift saves what an incomplete pass found, also when shutdown
// cancelled it. The previous record stays until the pass completes.
func (w *sourceWorker) keepUnfinishedDrift(ctx context.Context) {
	if !w.drift.unsaved {
		return
	}
	write, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err := w.saveDrift(write, w.drift.driftRecord); err != nil {
		log.WithError(err).WithFields(log.Fields{"platform": w.source.AdapterID, "instance_id": w.instance.ID}).
			Warn("conversation history drift of an unfinished verification was not saved")
		return
	}
	w.drift.unsaved = false
}

// completeVerification replaces the drift record and reports the pass once.
// In-memory state changes last, so a failed write repeats with the same result.
func (w *sourceWorker) completeVerification(ctx context.Context) error {
	entries, repeated := w.drift.next()
	if err := w.saveDrift(ctx, driftRecord{Previous: entries}); err != nil {
		return err
	}
	if err := w.markVerified(ctx); err != nil {
		return err
	}
	matched := len(w.drift.matched)
	w.drift = driftState{driftRecord: driftRecord{Previous: entries}}
	if len(entries) == 0 {
		return nil
	}
	entry := log.WithFields(log.Fields{"platform": w.source.AdapterID, "source": w.sourceLabel(), "instance_id": w.instance.ID})
	entry.WithFields(log.Fields{"drifted": len(entries), "matched": matched,
		"example_session_ids": examples(slices.Sorted(maps.Keys(entries)))}).
		Info("conversation history verification repaired drifted sessions")
	if len(repeated) > 0 {
		entry.WithFields(log.Fields{"repeated": len(repeated), "example_session_ids": examples(repeated)}).
			Warn("conversation history drifted again in consecutive verifications without a new source version")
	}
	return nil
}

func examples(ids []string) []string { return ids[:min(len(ids), driftExamples)] }
