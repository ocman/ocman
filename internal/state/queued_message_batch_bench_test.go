package state

import (
	"fmt"
	"testing"
)

// BenchmarkQueuedMessageCounts compares one batched keyed read against the
// per-session ListQueuedMessages loop the idle sweep used. The queue is sparse:
// most candidate sessions have no rows, which is the expensive shape for N+1.
func BenchmarkQueuedMessageCounts(b *testing.B) {
	d := openTestStateDB(b)
	ctx := b.Context()
	const keys = 2000
	all := make([]Key, keys)
	for i := range all {
		all[i] = Key{Platform: fmt.Sprintf("p%d", i%4), SessionID: fmt.Sprintf("session-%04d", i)}
	}
	for _, key := range all[:8] {
		if err := d.EnqueueMessage(ctx, QueuedMessage{ID: "q" + key.SessionID, Platform: key.Platform, SessionID: key.SessionID, Text: "held"}); err != nil {
			b.Fatal(err)
		}
	}
	b.Run("batched", func(b *testing.B) {
		for b.Loop() {
			counts, err := d.QueuedMessageCounts(ctx, all)
			if err != nil || counts[all[0]] != 1 {
				b.Fatal(err)
			}
		}
	})
	b.Run("per-session", func(b *testing.B) {
		for b.Loop() {
			for _, key := range all {
				listed, err := d.ListQueuedMessages(ctx, key.Platform, key.SessionID)
				if err != nil {
					b.Fatal(err)
				}
				_ = listed
			}
		}
	})
}
