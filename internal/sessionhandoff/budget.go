package sessionhandoff

import (
	"context"
	"fmt"

	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/transcriptbrief"
)

type historyItem = transcriptbrief.Item

// Read recent pages until the destination budget fills. Jump straight to the
// oldest page for the original task instead of walking an unbounded thread.
func (m *Module) prepareBrief(ctx context.Context, from platforms.Platform, a Segment, d *platforms.SessionDetail, after int, caps platforms.HandoffCapabilities, notes []string) (func(*platforms.SessionDetail) string, error) {
	if !caps.DeltaHistory {
		after = -1
	}
	budget := caps.MaxHistoryBytes
	if budget <= 0 {
		budget = 32000
	}
	budget = min(budget, 256000)
	total := d.TotalMessages
	// Refresh just the active tail after stopping. Closed ranges and older
	// pages must already be readable before we mutate the source.
	tail := min(total-a.Start, nativeHistoryCount(d.Messages))
	start := total - tail
	var prepared platforms.SessionDetail
	var items []historyItem
	size, offset, limit := 0, 0, historyWindow
	for {
		if err := m.merge(ctx, a, d, limit, offset, after, d.TotalMessages, false); err != nil {
			return nil, err
		}
		if d.HistoryRetryOffset != nil {
			return nil, platforms.ErrHistoryUnavailable
		}
		if offset == 0 && tail > 0 {
			if nativeHistoryCount(d.Messages) < tail {
				return nil, platforms.ErrHistoryUnavailable
			}
			prepared = *d
			prepared.Messages = trimNativeHistory(d.Messages, tail)
		}
		page := historyItems(d)
		for _, item := range page {
			size += len(item.Text) + 12
		}
		items = append(page, items...)
		count := nativeHistoryCount(d.Messages)
		offset += count
		if offset >= d.TotalMessages {
			break
		}
		if count == 0 {
			return nil, platforms.ErrHistoryUnavailable
		}
		limit = min(historyWindow, d.TotalMessages-offset)
		if size >= budget || offset >= 2000 {
			skipped := d.TotalMessages - offset - limit
			if skipped > 0 {
				notes = append(notes, fmt.Sprintf("Earlier history omitted: %d messages.", skipped))
				offset += skipped
			}
		}
		var err error
		d, err = from.Session(ctx, a.Binding, limit, offset)
		if err != nil {
			return nil, err
		}
		if d == nil || d.TotalMessages != total {
			return nil, platforms.ErrHistoryUnavailable
		}
	}
	return func(latest *platforms.SessionDetail) string {
		if latest == nil {
			return renderBrief(items, budget, notes)
		}
		active := *latest
		n := min(nativeHistoryCount(active.Messages), max(0, active.TotalMessages-start))
		active.Messages = trimNativeHistory(active.Messages, n)
		refreshStart := active.TotalMessages - n
		markDelivery(&active, a, refreshStart == a.Start)
		// Positions include hidden messages. Filter only after identifying
		// the exact suffix replaced by the refreshed page.
		replaced := prepared
		replaced.Messages = trimNativeHistory(prepared.Messages, tail-min(tail, max(0, refreshStart-start)))
		keep := len(items) - len(historyItems(&replaced))
		if refreshStart > total {
			notes = append(notes, "Earlier messages omitted while stopping the previous turn.")
		}
		return renderBrief(append(items[:keep:keep], historyItems(&active)...), budget, notes)
	}, nil
}

func renderBrief(items []historyItem, budget int, notes []string) string {
	return transcriptbrief.Render(items, budget, notes, prefix, separator)
}
