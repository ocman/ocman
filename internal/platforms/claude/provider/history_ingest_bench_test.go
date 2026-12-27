package claudeprovider

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/conversationingest"
	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/statev2"
)

type ingestSource struct {
	*HistoryReader
	committed chan struct{}
}

func (ingestSource) HistoryIdentity(context.Context) (platforms.HistoryIdentity, error) {
	return platforms.HistoryIdentity{Platform: "claude", SourceKey: "bench", Name: "bench"}, nil
}
func (s ingestSource) HistoryInventory(ctx context.Context) ([]db.HistoryEntry, error) {
	return s.Inventory(ctx)
}
func (s ingestSource) HistorySnapshot(ctx context.Context, id string) (*db.HistorySnapshot, error) {
	return s.Snapshot(ctx, id)
}
func (s ingestSource) HistoryDelta(ctx context.Context, id, cursor string) (*db.HistorySnapshot, error) {
	snapshot, _, err := s.Delta(ctx, id, cursor)
	return snapshot, err
}
func (s ingestSource) HistoryCommitted(context.Context, string, *db.HistorySnapshot) error {
	s.committed <- struct{}{}
	return nil
}

// BenchmarkLiveTranscriptIngest measures one appended message from the change
// hint to its commit, for transcripts of increasing size.
func BenchmarkLiveTranscriptIngest(b *testing.B) {
	for _, mb := range []int{1, 8} {
		b.Run(fmt.Sprintf("%dMB", mb), func(b *testing.B) {
			config := b.TempDir()
			dir := filepath.Join(config, "projects", "project")
			if err := os.MkdirAll(dir, 0700); err != nil {
				b.Fatal(err)
			}
			line := func(i int) string {
				var words strings.Builder
				for n := range 250 {
					fmt.Fprintf(&words, "%x ", (i*7919+n*104729)%65521)
				}
				return fmt.Sprintf("{\"type\":\"user\",\"uuid\":\"u-%d\",\"timestamp\":%q,\"message\":{\"role\":\"user\",\"content\":%q}}\n", i, time.Now().UTC().Format(time.RFC3339Nano), words.String())
			}
			var transcript strings.Builder
			next := 0
			for ; transcript.Len() < mb<<20; next++ {
				transcript.WriteString(line(next))
			}
			path := filepath.Join(dir, "session.jsonl")
			if err := os.WriteFile(path, []byte(transcript.String()), 0600); err != nil {
				b.Fatal(err)
			}
			index, err := OpenIndex(filepath.Join(b.TempDir(), "index.db"), config)
			if err != nil {
				b.Fatal(err)
			}
			defer index.Close()
			if err := index.Sync(b.Context()); err != nil {
				b.Fatal(err)
			}
			store, err := statev2.Open(filepath.Join(b.TempDir(), "state_conv.db"))
			if err != nil {
				b.Fatal(err)
			}
			defer store.Close()
			source := ingestSource{HistoryReader: &HistoryReader{index: index}, committed: make(chan struct{}, 16)}
			m := conversationingest.NewModule(conversationingest.Deps{Store: store, OwnerID: "bench", PollInterval: time.Hour, Debounce: time.Nanosecond,
				Sources: []conversationingest.Source{{AdapterID: "claude", Reader: source}}})
			ctx, cancel := context.WithCancel(b.Context())
			stopped := make(chan struct{})
			go func() { m.Run(ctx); close(stopped) }()
			defer func() { cancel(); <-stopped }()
			<-source.committed
			f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0600)
			if err != nil {
				b.Fatal(err)
			}
			defer f.Close()
			b.ReportAllocs()
			for b.Loop() {
				if _, err := f.WriteString(line(next)); err != nil {
					b.Fatal(err)
				}
				next++
				m.Observe("claude", "session")
				<-source.committed
			}
		})
	}
}
