package conversationingest

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/rawhistory"
	"github.com/ocman/ocman/internal/statev2"
)

type replayClock struct{ at time.Time }

func (c *replayClock) use(m *Module)           { m.now = func() time.Time { return c.at } }
func (c *replayClock) advance(d time.Duration) { c.at = c.at.Add(d) }

func storedReplay(t *testing.T, store *statev2.DB) string {
	t.Helper()
	archive, err := store.ReadRawReplay(t.Context(), sourceKey("replay"))
	if err != nil {
		t.Fatal(err)
	}
	r, err := gzip.NewReader(bytes.NewReader(archive.GZIP))
	if err != nil {
		t.Fatal(err)
	}
	var text string
	if err := json.NewDecoder(r).Decode(&text); err != nil {
		t.Fatal(err)
	}
	return text
}

func pendingMarker(t *testing.T, w *sourceWorker) string {
	t.Helper()
	value, err := w.module.deps.Store.SourceValue(t.Context(), w.instance.ID, replayPendingPrefix+"session")
	if err != nil {
		t.Fatal(err)
	}
	return value
}

// tick runs one due check and serves whatever it queued.
func tick(t *testing.T, w *sourceWorker) {
	t.Helper()
	w.module.requestDueReplays(t.Context())
	w.mu.Lock()
	queued := len(w.dirty)
	w.mu.Unlock()
	if queued > 0 {
		w.sweep(t.Context())
	}
}

func TestReplayCaptureThrottlesActiveSessions(t *testing.T) {
	w, f, store := replayImporter(t)
	clock := &replayClock{at: time.Now()}
	clock.use(w.module)
	importReplay(t, w)
	for _, text := range []string{"one", "two"} {
		clock.advance(time.Minute)
		f.write(text)
		importReplay(t, w)
	}
	if f.captures != 1 || storedReplay(t, store) != "start" || pendingMarker(t, w) == "" {
		t.Fatalf("captures=%d marker=%q", f.captures, pendingMarker(t, w))
	}
	// A change arriving once the interval has passed captures inline.
	clock.advance(replayInterval)
	f.write("three")
	importReplay(t, w)
	if f.captures != 2 || storedReplay(t, store) != "three" || pendingMarker(t, w) != "" {
		t.Fatalf("captures=%d marker=%q", f.captures, pendingMarker(t, w))
	}
	clock.advance(time.Minute)
	f.write("four")
	importReplay(t, w)
	if f.captures != 2 {
		t.Fatal("inline capture did not restart the interval")
	}
}

func TestIdleSessionGetsFinalReplayWithoutAnotherChange(t *testing.T) {
	w, f, store := replayImporter(t)
	clock := &replayClock{at: time.Now()}
	clock.use(w.module)
	importReplay(t, w)
	f.write("final")
	importReplay(t, w)
	clock.advance(replayInterval - time.Second)
	tick(t, w)
	if f.captures != 1 {
		t.Fatal("captured before the interval passed")
	}
	clock.advance(time.Second)
	tick(t, w)
	if f.captures != 2 || storedReplay(t, store) != "final" || pendingMarker(t, w) != "" {
		t.Fatalf("no final capture: %d %q", f.captures, storedReplay(t, store))
	}
	if _, revision := importText(t, store, sourceKey("replay")); revision != 2 {
		t.Fatalf("capture rewrote unchanged content: revision %d", revision)
	}
	clock.advance(24 * time.Hour)
	tick(t, w)
	if f.captures != 2 || len(w.replays) != 0 {
		t.Fatalf("settled session kept capturing: %d %v", f.captures, w.replays)
	}
}

func TestPendingReplaySurvivesRestart(t *testing.T) {
	w, f, store := replayImporter(t)
	importReplay(t, w)
	f.write("before restart")
	importReplay(t, w)

	restarted := NewModule(w.module.deps).workers[0]
	restarted.source, restarted.journaled = w.source, true
	if err := restarted.ensureInstance(t.Context()); err != nil {
		t.Fatal(err)
	}
	tick(t, restarted)
	if storedReplay(t, store) != "before restart" || pendingMarker(t, restarted) != "" {
		t.Fatalf("restart lost the pending capture: %q", storedReplay(t, store))
	}
}

func TestFailedFinalReplayStaysPendingAndBacksOff(t *testing.T) {
	w, f, store := replayImporter(t)
	clock := &replayClock{at: time.Now()}
	clock.use(w.module)
	importReplay(t, w)
	f.write("final")
	importReplay(t, w)
	clock.advance(replayInterval)
	f.err = errors.New("source unavailable")
	tick(t, w)
	if pendingMarker(t, w) == "" {
		t.Fatal("failed capture dropped its marker")
	}
	if due := w.dueReplays(clock.at.Add(time.Minute)); len(due) != 0 {
		t.Fatal("failed capture is requested on every check")
	}
	clock.advance(replayInterval)
	f.err = nil
	tick(t, w)
	if storedReplay(t, store) != "final" || pendingMarker(t, w) != "" {
		t.Fatal("capture did not recover")
	}
}

func TestPendingReplayEndsWithItsSourceOrWindow(t *testing.T) {
	for name, end := range map[string]func(*replayHistory){
		"source deleted": func(f *replayHistory) { f.err, f.entries = platforms.ErrNotFound, nil },
		"window passed":  func(f *replayHistory) { f.age = rawhistory.Window + time.Hour },
	} {
		t.Run(name, func(t *testing.T) {
			w, f, _ := replayImporter(t)
			clock := &replayClock{at: time.Now()}
			clock.use(w.module)
			importReplay(t, w)
			f.write("final")
			importReplay(t, w)
			clock.advance(replayInterval)
			end(f)
			tick(t, w)
			if pendingMarker(t, w) != "" || len(w.replays) != 0 {
				t.Fatalf("obsolete capture stays pending: %+v", w.replays)
			}
		})
	}
}

func TestReplayBookkeepingFailureFailsTheImport(t *testing.T) {
	w, _, store := replayImporter(t)
	importReplay(t, w)
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	if err := w.markReplayPending(t.Context(), "session"); err == nil || w.replayPending("session") {
		t.Fatal("unsaved marker was treated as pending")
	}
	w.restorePendingReplay("session")
	for name, captured := range map[string]bool{"captured": true, "nothing to capture": false} {
		if err := w.replayCaptured(t.Context(), "session", captured); err == nil || !w.replayPending("session") {
			t.Fatalf("%s: lost the pending capture on a failed write", name)
		}
	}
	if err := w.saveReplay(t.Context(), sourceKey("replay"), &rawhistory.Snapshot{UpdatedAt: time.Now().UnixMilli()}, nil); err == nil {
		t.Fatal("failed capture reported success")
	}
}

// The module's own check must reach the worker without a source change.
func TestRunningModuleCapturesPendingReplay(t *testing.T) {
	w, f, store := replayImporter(t)
	importReplay(t, w)
	f.write("final")
	importReplay(t, w)
	m := NewModule(w.module.deps)
	m.workers[0].source = w.source
	stop := runModule(t, m)
	defer stop()
	eventually(t, "pending marker was not loaded", func() bool { return m.workers[0].replayPending("session") || storedReplay(t, store) == "final" })
	m.requestDueReplays(t.Context())
	eventually(t, "final replay was not captured", func() bool { return storedReplay(t, store) == "final" })
}
