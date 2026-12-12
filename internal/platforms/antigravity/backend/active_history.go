package backend

import (
	"context"
	"slices"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/providerprotocol"
)

// Antigravity writes individual steps before session/prompt returns. Remove
// their temporary IDs as soon as ingestion confirms them. Keep the original
// view for settlement, which still needs the entire turn to match history.
func (b *backend) confirmActive(ctx context.Context, s *session, receipt providerprotocol.HistoryConfirmation) error {
	b.mu.Lock()
	t := s.turn
	if t == nil || len(s.view) == 0 || s.view[len(s.view)-1].covered || len(receipt.Entries) == 0 {
		b.mu.Unlock()
		return nil
	}
	view := slices.Clone(s.view)
	chain := b.pendingLocked(s, t, view[:1], false)
	b.mu.Unlock()

	snapshot, err := b.history.HistorySnapshot(ctx, s.id)
	if err != nil {
		return ctx.Err() // A later receipt or settlement can retry.
	}
	prompt := locate(snapshot, chain)[len(chain)-1]
	if len(prompt) == 0 {
		return nil
	}
	start := slices.IndexFunc(snapshot.Messages, func(m db.Message) bool { return m.ID == prompt[0].id })
	native := nativeViews(snapshot)[start:]
	var indices []int
	var events []providerprotocol.Event
	for i, m := range view {
		placed, used := place(native, settledTurn{view: view[i : i+1]})
		if placed == nil || !matchesReceipt(placed, receipt) {
			break
		}
		native = native[used:]
		if !m.covered {
			indices = append(indices, i)
			events = append(events, event("message.removed", map[string]any{
				"sessionID": s.id, "messageID": m.id, "replacementID": placed[0].id,
			}))
		}
	}
	if len(indices) == 0 {
		return nil
	}
	t.content.Lock()
	defer t.content.Unlock()
	select {
	case <-t.returned:
		return nil
	default:
	}
	last := indices[len(indices)-1]
	n := 0
	_, err = b.sup.PublishIf(func() bool {
		b.mu.Lock()
		defer b.mu.Unlock()
		return s.turn == t && !s.view[indices[0]].covered && s.view[last].text == view[last].text && s.view[last].thought == view[last].thought
	}, func(providerprotocol.Event) {
		b.mu.Lock()
		s.view[indices[n]].covered = true
		b.mu.Unlock()
		n++
	}, events...)
	return err
}
