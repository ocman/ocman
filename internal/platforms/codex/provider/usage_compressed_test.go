package codexprovider

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/klauspost/compress/zstd"

	"github.com/ocman/ocman/internal/db"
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
	// Status and message identity do not depend on it.
	native, err := h.NativeSnapshot(t.Context(), thread.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got := StoredLifecycle(native); *got != *StoredLifecycle(want) {
		t.Errorf("lifecycle = %+v", got)
	}
}

// Compression can replace the rollout after the snapshot sampled its version.
func TestUsageOfRolloutReplacedDuringRead(t *testing.T) {
	path := filepath.Join(t.TempDir(), "rollout.jsonl")
	write := func(path string) {
		t.Helper()
		if err := os.WriteFile(path, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	remove := func(path string) {
		t.Helper()
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
	thread := &codexappserver.Thread{UpdatedAt: 7, Path: path}
	h := &HistoryReader{}
	write(path)
	version := threadVersion(thread)
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := rolloutUnchanged(path, st); err != nil {
		t.Fatalf("untouched rollout = %v", err)
	}
	remove(path)
	if err := rolloutUnchanged(path, st); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("removed rollout = %v", err)
	}
	if _, err := h.usageAt(thread, version, usageVerified); !errors.Is(err, db.ErrHistoryChanged) {
		t.Errorf("rollout removed after sampling = %v", err)
	}
	if err := os.WriteFile(path+".zst", []byte{0x28, 0xb5, 0x2f, 0xfd, 0x20, 0x00, 0x01, 0x00, 0x00}, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path+".zst", st.ModTime(), st.ModTime()); err != nil {
		t.Fatal(err)
	}
	if _, err := h.usageAt(thread, version, usageVerified); !errors.Is(err, db.ErrHistoryChanged) {
		t.Errorf("rollout compressed after sampling = %v", err)
	}
	if _, err := h.usageAt(thread, threadVersion(thread), usageVerified); err != nil {
		t.Errorf("settled compressed rollout = %v", err)
	}
	// A compressed file that cannot be looked up is not a missing one.
	remove(path + ".zst")
	if err := os.Symlink(path+".zst", path+".zst"); err != nil {
		t.Fatal(err)
	}
	if _, err := h.usageAt(thread, threadVersion(thread), usageVerified); err == nil || errors.Is(err, os.ErrNotExist) {
		t.Errorf("failed lookup = %v", err)
	}
}
