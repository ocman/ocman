package sessionhandoff

import (
	"cmp"
	"context"
	"encoding/json"
	"slices"
	"time"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	log "github.com/sirupsen/logrus"
)

// Keep the native position from the original page. An append changes its
// offset from the tail, so rebase that offset once on the observed count.
func noticeRow(ctx context.Context, read segmentReader, id string, total, offset int) (*platforms.SessionDetail, error) {
	if read == nil || offset < 0 {
		return nil, platforms.ErrHistoryUnavailable
	}
	for range 2 {
		d, err := read(ctx, id, 1, offset)
		if err != nil {
			return nil, err
		}
		if d == nil || d.TotalMessages < total {
			break
		}
		if d.TotalMessages == total {
			return d, nil
		}
		offset += d.TotalMessages - total
		total = d.TotalMessages
	}
	return nil, platforms.ErrHistoryUnavailable
}

func noticeReadFailed(s Segment, err error) {
	log.WithError(err).WithFields(log.Fields{"session_id": s.Binding, "platform": s.Platform}).Warn("reading handoff display notices")
}

func failureHistoryCutoff(platform string, ownerAt int64) int64 {
	if owner, _ := platforms.SplitPlatformID(platform); owner != "" {
		return ownerAt
	}
	return time.Now().UnixMilli()
}

func firstNativeAt(page *platforms.SessionDetail) int64 {
	for _, msg := range page.Messages {
		if !isHistoryNotice(msg) {
			return msg.TimeCreated
		}
	}
	return 0
}

// Owner overlays start at the oldest requested native row and have no upper
// bound. At an activation's start, include the gap before that first row too.
// Read the preceding row (or an empty page at the origin) for its overlay,
// without importing its native message or spending a pagination slot.
func (m *Module) pageNotices(ctx context.Context, s Segment, page *platforms.SessionDetail, read segmentReader, offset int, atStart bool) error {
	owner, _ := platforms.SplitPlatformID(s.Platform)
	local := owner == "" && m.LocalNotices != nil
	start := firstNativeAt(page)
	if atStart && (s.FailureStartAt != 0 || s.Start == 0) {
		start = s.FailureStartAt
		extra := &platforms.SessionDetail{}
		if local {
			m.LocalNotices(ctx, s.Platform, s.Binding, extra)
		} else if owner != "" {
			var err error
			extra, err = noticeRow(ctx, read, s.Binding, page.TotalMessages, page.TotalMessages-s.Start)
			if err != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				noticeReadFailed(s, err)
				extra = nil
			}
		}
		if extra != nil {
			addNotices(page, extra)
		}
	} else if local && s.End.Valid {
		m.LocalNotices(ctx, s.Platform, s.Binding, page)
	}
	if nativeHistoryCount(page.Messages) == len(page.Messages) {
		return nil
	}
	end := s.FailureEndAt
	// Within an activation (and across legacy boundaries), the next native
	// row owns notices at or after its timestamp.
	if offset > 0 && (end == 0 || offset > page.TotalMessages-int(s.End.Int64) || !s.End.Valid) {
		boundary, err := noticeRow(ctx, read, s.Binding, page.TotalMessages, offset-1)
		if err != nil || nativeHistoryCount(boundary.Messages) != 1 {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if err == nil {
				err = platforms.ErrHistoryUnavailable
			}
			noticeReadFailed(s, err)
			filterHistoryNotices(page, isHistoryNotice)
			return nil
		}
		end = firstNativeAt(boundary)
	}
	filterHistoryNotices(page, func(msg db.Message) bool {
		return isHistoryNotice(msg) && (msg.TimeCreated < start || end != 0 && msg.TimeCreated >= end)
	})
	return nil
}

func addNotices(page, extra *platforms.SessionDetail) {
	seen := map[string]bool{}
	for _, msg := range page.Messages {
		seen[msg.ID] = true
	}
	added := map[string]bool{}
	for _, msg := range extra.Messages {
		if isHistoryNotice(msg) && !seen[msg.ID] {
			page.Messages = append(page.Messages, msg)
			added[msg.ID] = true
		}
	}
	if len(added) == 0 {
		return
	}
	for _, part := range extra.Parts {
		if added[part.MessageID] {
			page.Parts = append(page.Parts, part)
		}
	}
	slices.SortStableFunc(page.Messages, func(a, b db.Message) int { return cmp.Compare(a.TimeCreated, b.TimeCreated) })
	slices.SortStableFunc(page.Parts, func(a, b db.Part) int { return cmp.Compare(a.TimeCreated, b.TimeCreated) })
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
