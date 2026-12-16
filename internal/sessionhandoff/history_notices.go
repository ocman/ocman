package sessionhandoff

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
)

func failureHistoryCutoff(platform string, ownerAt int64) int64 {
	if owner, _ := platforms.SplitPlatformID(platform); owner != "" {
		return ownerAt
	}
	return time.Now().UnixMilli()
}

func restrictFailureNotices(page *platforms.SessionDetail, s Segment) {
	if page == nil || (s.FailureStartAt == 0 && s.FailureEndAt == 0) {
		return
	}
	filterHistoryNotices(page, func(msg db.Message) bool {
		return strings.HasPrefix(msg.ID, "ocman-failure-") &&
			(msg.TimeCreated < s.FailureStartAt || (s.FailureEndAt != 0 && msg.TimeCreated >= s.FailureEndAt))
	})
}

func readClosedHistoryPage(ctx context.Context, s Segment, read segmentReader, total, n, skip int) (*platforms.SessionDetail, error) {
	afterEnd := total - int(s.End.Int64)
	page, err := read(ctx, s.Binding, n, afterEnd+skip)
	restrictFailureNotices(page, s)
	if s.FailureEndAt != 0 {
		return page, err
	}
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
	filterHistoryNotices(page, func(msg db.Message) bool { return isHistoryNotice(msg) && (before <= 0 || msg.TimeCreated >= before) })
}

func filterHistoryNotices(page *platforms.SessionDetail, omit func(db.Message) bool) {
	discard := map[string]bool{}
	messages := page.Messages[:0]
	for _, msg := range page.Messages {
		if omit(msg) {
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

func trimActiveHistory(messages []db.Message, keep int, failureRangeKnown bool) []db.Message {
	if keep != 0 || !failureRangeKnown {
		return trimNativeHistory(messages, keep)
	}
	// An activation can fail before it produces its first native row.
	// The owner cutoff already filtered failures from earlier activations.
	kept := messages[:0]
	for _, msg := range messages {
		if strings.HasPrefix(msg.ID, "ocman-failure-") {
			kept = append(kept, msg)
		}
	}
	return kept
}
