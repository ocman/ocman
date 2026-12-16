package sessionhandoff

import (
	"context"
	"encoding/json"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
)

func readClosedHistoryPage(ctx context.Context, s Segment, read segmentReader, total, n, skip int) (*platforms.SessionDetail, error) {
	afterEnd := total - int(s.End.Int64)
	page, err := read(ctx, s.Binding, n, afterEnd+skip)
	if err != nil || page == nil || afterEnd == 0 || nativeHistoryCount(page.Messages) == len(page.Messages) {
		return page, err
	}
	// Use the first excluded native row as an owner-local time boundary.
	// No comparison between the hub and a remote owner's clocks is needed.
	boundary, err := read(ctx, s.Binding, 1, afterEnd-1)
	if err != nil {
		return nil, err
	}
	if boundary == nil || boundary.TotalMessages != total || nativeHistoryCount(boundary.Messages) != 1 {
		return nil, platforms.ErrHistoryUnavailable
	}
	for _, msg := range boundary.Messages {
		if !isHistoryNotice(msg) {
			discardLaterNotices(page, msg.TimeCreated)
			break
		}
	}
	return page, nil
}

func discardLaterNotices(page *platforms.SessionDetail, before int64) {
	discard := map[string]bool{}
	messages := page.Messages[:0]
	for _, msg := range page.Messages {
		if isHistoryNotice(msg) && (before <= 0 || msg.TimeCreated >= before) {
			discard[msg.ID] = true
		} else {
			messages = append(messages, msg)
		}
	}
	page.Messages = messages
	parts := page.Parts[:0]
	for _, p := range page.Parts {
		if !discard[p.MessageID] {
			parts = append(parts, p)
		}
	}
	page.Parts = parts
}

func isHistoryNotice(msg db.Message) bool {
	var data struct{ Role string }
	return json.Unmarshal(msg.Data, &data) == nil && data.Role == "notice"
}

func nativeHistoryCount(messages []db.Message) int {
	n := 0
	for _, msg := range messages {
		if !isHistoryNotice(msg) {
			n++
		}
	}
	return n
}

// Keep notices adjacent to the retained tail without spending a native slot.
func trimNativeHistory(messages []db.Message, keep int) []db.Message {
	if keep == 0 {
		return nil
	}
	for i := len(messages) - 1; i >= 0; i-- {
		if !isHistoryNotice(messages[i]) {
			keep--
			if keep == 0 {
				return messages[i:]
			}
		}
	}
	return messages
}
