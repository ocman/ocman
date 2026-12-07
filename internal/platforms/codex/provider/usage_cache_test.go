package codexprovider

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/klauspost/compress/zstd"
)

func TestRolloutUsageCacheDoesNotReparsePrefix(t *testing.T) {
	data, err := os.ReadFile(extras + "rollout.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "rollout.jsonl")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	var cache rolloutUsageCache
	if _, err := cache.read(path); err != nil {
		t.Fatal(err)
	}
	before := cache.bytes
	if _, err := cache.read(path); err != nil {
		t.Fatal(err)
	}
	if cache.bytes != before {
		t.Fatalf("unchanged rollout reread %d bytes", cache.bytes-before)
	}
	tail := []byte("{\"type\":\"event_msg\",\"payload\":{\"type\":\"task_started\",\"turn_id\":\"new\",\"model_context_window\":12345}}\n")
	if err := os.WriteFile(path, append(data, tail...), 0600); err != nil {
		t.Fatal(err)
	}
	got, err := cache.read(path)
	if err != nil {
		t.Fatal(err)
	}
	want, err := ReadRolloutUsage(path)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("incremental usage differs: got %v want %v", got, want)
	}
	if cache.bytes-before != int64(len(tail)) {
		t.Fatalf("append parsed %d bytes, want only %d", cache.bytes-before, len(tail))
	}
}

func TestRolloutUsageCacheIsBoundedAndSupportsCompressedFiles(t *testing.T) {
	data, err := os.ReadFile(extras + "rollout.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	enc, err := zstd.NewWriter(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer enc.Close()
	dir := t.TempDir()
	path := filepath.Join(dir, "rollout.jsonl.zst")
	if err := os.WriteFile(path, enc.EncodeAll(data, nil), 0600); err != nil {
		t.Fatal(err)
	}
	var cache rolloutUsageCache
	got, err := cache.read(path)
	if err != nil {
		t.Fatal(err)
	}
	checkRecordedUsage(t, got)
	before := cache.bytes
	if _, err := cache.read(path); err != nil || cache.bytes != before {
		t.Fatalf("unchanged compressed rollout reread: %v", err)
	}
	for i := range 65 {
		path := filepath.Join(dir, fmt.Sprintf("%d.jsonl", i))
		if err := os.WriteFile(path, []byte("{}\n"), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := cache.read(path); err != nil {
			t.Fatal(err)
		}
	}
	if len(cache.files) != 64 {
		t.Fatalf("usage cache grew to %d entries", len(cache.files))
	}
}
