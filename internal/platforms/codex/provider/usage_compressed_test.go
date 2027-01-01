package codexprovider

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/klauspost/compress/zstd"

	codexappserver "github.com/ocman/ocman/internal/platforms/codex/appserver"
)

// Codex compresses cold rollouts to <path>.zst, removes the original and keeps
// reporting the original path.
func TestSnapshotKeepsUsageOfCompressedRollout(t *testing.T) {
	thread := load[codexappserver.ThreadReadResponse](t, extras+"thread-read.json").Thread
	data, err := os.ReadFile(extras + "rollout.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	thread.Path = filepath.Join(t.TempDir(), "rollout.jsonl")
	if err := os.WriteFile(thread.Path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	h := &HistoryReader{Client: &fakeHistory{threads: []*codexappserver.Thread{&thread},
		turns: load[struct{ Data []codexappserver.Turn }](t, extras+"turns.json").Data,
		items: load[struct{ Data []codexappserver.ItemEntry }](t, extras+"items.json").Data}}
	want, err := h.Snapshot(t.Context(), thread.ID)
	if err != nil {
		t.Fatal(err)
	}
	enc, err := zstd.NewWriter(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer enc.Close()
	if err := os.WriteFile(thread.Path+".zst", enc.EncodeAll(data, nil), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(thread.Path); err != nil {
		t.Fatal(err)
	}
	got, err := h.Snapshot(t.Context(), thread.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got.Messages, want.Messages) {
		t.Error("compressing the rollout changed the stored usage")
	}
	// Sessions already stored without usage carry the bare update time as their
	// version. It must differ now, so that they are read again.
	if bare := threadVersion(&codexappserver.Thread{UpdatedAt: thread.UpdatedAt, Name: thread.Name}); got.Version == bare {
		t.Errorf("version %q ignores the compressed rollout", got.Version)
	}
	// Storing zeros for a rollout that exists but cannot be read loses usage.
	if err := os.WriteFile(thread.Path+".zst", []byte("not zstd"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := h.Snapshot(t.Context(), thread.ID); err == nil {
		t.Error("an unreadable rollout was stored as zero usage")
	}
}
