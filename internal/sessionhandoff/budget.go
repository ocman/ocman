package sessionhandoff

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/ocman/ocman/internal/platforms"
)

type historyItem struct{ role, text string }

// Read recent pages until the destination budget fills. Jump straight to the
// oldest page for the original task instead of walking an unbounded thread.
func (m *Module) brief(ctx context.Context, from platforms.Platform, a Segment, d *platforms.SessionDetail, after int, caps platforms.HandoffCapabilities, notes []string) (string, error) {
	if !caps.DeltaHistory {
		after = -1
	}
	budget := caps.MaxHistoryBytes
	if budget <= 0 {
		budget = 32000
	}
	budget = min(budget, 256000)
	total := d.TotalMessages
	var items []historyItem
	size, offset, limit := 0, 0, historyWindow
	for {
		if err := m.Merge(ctx, a, d, limit, offset, after); err != nil {
			return "", err
		}
		if d.HistoryRetryOffset != nil {
			return "", platforms.ErrHistoryUnavailable
		}
		page := historyItems(d)
		for _, item := range page {
			size += len(item.text) + 12
		}
		items = append(page, items...)
		offset += len(d.Messages)
		if offset >= d.TotalMessages {
			break
		}
		if len(d.Messages) == 0 {
			return "", platforms.ErrHistoryUnavailable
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
			return "", err
		}
		if d == nil || d.TotalMessages != total {
			return "", platforms.ErrHistoryUnavailable
		}
	}
	return renderBrief(items, budget, notes), nil
}

func (h historyItem) line() string {
	data, _ := json.Marshal([2]string{h.role, h.text})
	return string(data) + "\n"
}

// Only the first request and latest message may be excerpted. Preserve both
// ends of oversized text, on rune boundaries, and account for JSON escaping.
func (h historyItem) excerpt(room int) string {
	if room < 48 {
		return ""
	}
	for n := min(room/2, len(h.text)/2); n > 0; n = n * 3 / 4 {
		start, end := n, len(h.text)-n
		for start > 0 && !utf8.RuneStart(h.text[start]) {
			start--
		}
		for end < len(h.text) && !utf8.RuneStart(h.text[end]) {
			end++
		}
		line := historyItem{h.role, h.text[:start] + " … [excerpt] … " + h.text[end:]}.line()
		if len(line) <= room {
			return line
		}
	}
	return ""
}

func renderBrief(items []historyItem, budget int, notes []string) string {
	if len(items) == 0 && len(notes) == 0 {
		return ""
	}
	room := budget - len(prefix) - len(separator)
	if room < 64 {
		return ""
	}
	var footer strings.Builder
	for _, note := range notes {
		line := strings.ReplaceAll(note, "\n", " ") + "\n"
		if footer.Len()+len(line) > room/2 {
			footer.WriteString("Additional notes omitted.\n")
			break
		}
		footer.WriteString(line)
	}
	room -= footer.Len()
	lines := make([]string, len(items))
	first := -1
	for i, item := range items {
		if item.role == "user" {
			first = i
			break
		}
	}
	// Reserve space for the coverage notice only when the full set won't fit.
	used := 0
	for i, item := range items {
		lines[i] = item.line()
		used += len(lines[i])
	}
	if used > room {
		room -= 48
		if first >= 0 && first < len(items)-1 {
			if len(lines[first]) > room/2 {
				lines[first] = items[first].excerpt(room / 2)
			}
			room -= len(lines[first])
		} else {
			first = -1
		}
		omitted := 0
		for i := len(lines) - 1; i >= 0; i-- {
			if i == first && lines[i] != "" {
				continue
			}
			if len(lines[i]) > room {
				lines[i] = ""
				if i == len(lines)-1 {
					lines[i] = items[i].excerpt(room)
				}
			}
			if lines[i] == "" {
				omitted++
			}
			room -= len(lines[i])
		}
		if omitted > 0 {
			fmt.Fprintf(&footer, "History omitted: %d messages.\n", omitted)
		}
	}
	return prefix + strings.Join(lines, "") + footer.String() + separator
}
