package conversationingest

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/rawhistory"
	"github.com/ocman/ocman/internal/statev2"
)

// replayHistory captures like Claude and Codex: each eligible read encodes the
// complete source, which here is the current text.
type replayHistory struct {
	*fakeHistory
	captures int
	age      time.Duration
	err      error
}

func (f *replayHistory) HistorySnapshot(ctx context.Context, id string) (*db.HistorySnapshot, error) {
	return f.HistoryDelta(ctx, id, "")
}

func (f *replayHistory) HistoryDelta(ctx context.Context, id, _ string) (*db.HistorySnapshot, error) {
	if f.err != nil {
		return nil, f.err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	text := f.key
	snapshot := historySnapshot(text)
	snapshot.SourceCursor = text
	updated := time.Now().Add(-f.age).UnixMilli()
	snapshot.Session.TimeUpdated = updated
	if rawhistory.ShouldCapture(ctx, updated) {
		f.captures++
		archive, err := rawhistory.EncodeJSON("test", updated, text)
		if err != nil {
			return nil, err
		}
		snapshot.RawReplay = archive
	}
	return snapshot, nil
}

func (f *replayHistory) HistoryIdentity(context.Context) (platforms.HistoryIdentity, error) {
	return platforms.HistoryIdentity{Platform: "opencode", SourceKey: "replay", Name: "test"}, nil
}

func (f *replayHistory) write(text string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.key = text
}

func replayImporter(t *testing.T) (*sourceWorker, *replayHistory, *statev2.DB) {
	t.Helper()
	f := &replayHistory{fakeHistory: fakeSource("start")}
	m, store := testImporter(t, f.fakeHistory)
	w := m.workers[0]
	w.source.Reader, w.source.AdapterID, w.journaled = f, "replay", true
	if err := w.ensureInstance(t.Context()); err != nil {
		t.Fatal(err)
	}
	return w, f, store
}

func importReplay(t *testing.T, w *sourceWorker) {
	t.Helper()
	if _, err := w.importSession(t.Context(), db.HistoryEntry{ID: "session", Version: "v1"}); err != nil {
		t.Fatal(err)
	}
}

func TestLiveImportsDoNotRecaptureTheWholeReplay(t *testing.T) {
	w, f, store := replayImporter(t)
	for i := range 20 {
		f.write(fmt.Sprintf("chunk %d", i))
		importReplay(t, w)
	}
	if text, revision := importText(t, store, sourceKey("replay")); text != "chunk 19" || revision != 20 {
		t.Fatalf("content was not imported live: %q at %d", text, revision)
	}
	if f.captures != 1 {
		t.Fatalf("20 live imports captured the complete source %d times, want 1", f.captures)
	}
}
