package conversationingest

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	log "github.com/sirupsen/logrus"

	"github.com/ocman/ocman/internal/statev2"
)

const (
	verifyDriftKey     = "verify-drift"
	driftPendingPrefix = "verify-drift-pending/"
	driftExamples      = 5
)

// driftEntry is one session that drifted in the last completed verification.
type driftEntry struct {
	Version string `json:"version"`
	Passes  int    `json:"passes"` // consecutive passes, including that one
}

// driftState spans every run of one verification pass, until it completes.
type driftState struct {
	previous map[string]driftEntry // last completed pass, stored under verifyDriftKey
	// current maps each session drifted in this pass to its version. Every entry
	// has a driftPendingPrefix marker, committed with the repair: once repaired,
	// a session matches, so a restarted pass could not find its drift again.
	current map[string]string
	matched map[string]bool // not persisted; a restart rereads every session
}

// loadDrift treats missing or unreadable data as no previous record.
func loadDrift(saved map[string]string) driftState {
	d := driftState{current: map[string]string{}, matched: map[string]bool{}}
	if json.Unmarshal([]byte(saved[verifyDriftKey]), &d.previous) != nil {
		d.previous = nil
	}
	for key, version := range saved {
		if id, ok := strings.CutPrefix(key, driftPendingPrefix); ok {
			d.current[id] = version
		}
	}
	return d
}

// drifts reports whether committing this version during a verification repairs
// content that changed under an unchanged hint.
func (w *sourceWorker) drifts(id, version string) bool {
	hint, hinted := w.versions[id]
	return w.verifying && hinted && hint == version
}

// noteDrift mirrors a committed marker. Drift wins over a match, because a
// resumed pass can reread a session it already repaired.
func (d *driftState) noteDrift(id, version string) {
	d.current[id] = version
	delete(d.matched, id)
}

func (d *driftState) noteMatch(id string) {
	if _, drifted := d.current[id]; !drifted {
		d.matched[id] = true
	}
}

// next returns the record replacing previous and the sessions that repeated.
func (d *driftState) next() (map[string]driftEntry, []string) {
	entries := make(map[string]driftEntry, len(d.current))
	var repeated []string
	for id, version := range d.current {
		entry := driftEntry{Version: version, Passes: 1}
		if before, ok := d.previous[id]; ok && before.Version == version {
			entry.Passes = before.Passes + 1
			repeated = append(repeated, id)
		}
		entries[id] = entry
	}
	slices.Sort(repeated)
	return entries, repeated
}

// completeVerification replaces the drift record and reports the pass once. One
// transaction moves the record, the markers and the verification time, so an
// interrupted completion repeats with the same result. Logging follows the
// commit, so a crash in between loses this report rather than repeating it.
func (w *sourceWorker) completeVerification(ctx context.Context) error {
	entries, repeated := w.drift.next()
	state := map[string]string{verifyDriftKey: ""}
	if len(entries) > 0 {
		raw, err := json.Marshal(entries)
		if err != nil {
			return err
		}
		state[verifyDriftKey] = string(raw)
	}
	for id := range w.drift.current {
		state[driftPendingPrefix+id] = ""
	}
	now := time.Now()
	state[verifiedAtKey] = strconv.FormatInt(now.UnixMilli(), 10)
	if _, err := w.module.deps.Store.ApplySource(ctx, statev2.Key{InstanceID: w.instance.ID}, statev2.SourceUpdate{State: state}); err != nil {
		return fmt.Errorf("completing history verification: %w", err)
	}
	w.verifiedAt = now
	matched := len(w.drift.matched)
	w.drift = driftState{previous: entries, current: map[string]string{}, matched: map[string]bool{}}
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
