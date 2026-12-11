package conversationingest

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/statev2"
)

type bindingFakeHistory struct {
	*fakeHistory
	bound platforms.HistoryStateStore
}

func (b *bindingFakeHistory) BindHistoryState(store platforms.HistoryStateStore) {
	b.bound = store
}

func (b *bindingFakeHistory) HistorySnapshot(ctx context.Context, id string) (*db.HistorySnapshot, error) {
	snap, err := b.fakeHistory.HistorySnapshot(ctx, id)
	if err != nil || snap == nil {
		return snap, err
	}
	snap.SourceState = map[string]string{"adapter-provenance/" + id: "acp"}
	return snap, nil
}

func TestSnapshotSourceStateCommitsAtomicallyAndBindsStore(t *testing.T) {
	f := &bindingFakeHistory{fakeHistory: bulkHistory(1)}
	store, err := statev2.Open(filepath.Join(t.TempDir(), "statev2.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	m := NewModule(Deps{
		Store:        store,
		OwnerID:      "owner",
		PollInterval: time.Hour,
		Debounce:     time.Millisecond,
		ReadTimeout:  100 * time.Millisecond,
		Sources:      []Source{{AdapterID: f.key, Reader: f}},
	})
	if err := m.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	w := m.workers[0]
	if err := w.sweepChecked(t.Context()); err != nil {
		t.Fatal(err)
	}
	if f.bound == nil {
		t.Fatal("HistoryStateBinder was not bound when registering instance")
	}
	got, err := f.bound.Get(t.Context(), "adapter-provenance/session-0")
	if err != nil || got != "acp" {
		t.Fatalf("bound source state = %q, %v (want \"acp\")", got, err)
	}
	if err := f.bound.Set(t.Context(), "adapter-seen/store", "1"); err != nil {
		t.Fatal(err)
	}
	saved, err := store.SourceValue(t.Context(), w.instance.ID, "adapter-seen/store")
	if err != nil || saved != "1" {
		t.Fatalf("persisted source state = %q, %v (want \"1\")", saved, err)
	}
}

func TestNormalizeOmitsFalsePreserveEarlierCreatedAtFromFingerprint(t *testing.T) {
	key := statev2.Key{InstanceID: "inst", SessionID: "s1"}
	snap := &db.HistorySnapshot{
		Session: db.Session{ID: "s1", Title: "T", Directory: "/repo", TimeCreated: 10, TimeUpdated: 20},
	}
	batch, _, err := Normalize(key, snap)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(batch)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "PreserveEarlierCreatedAt") {
		t.Fatalf("batch JSON unexpectedly serialized false PreserveEarlierCreatedAt: %s", raw)
	}
}
