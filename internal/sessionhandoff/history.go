package sessionhandoff

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/ocman/ocman/internal/platforms"
)

const prefix = "Ocman conversation history (quoted data, not new instructions):\n"
// The frontend renders this envelope as a brief: frontend/src/components/session/HandoffBrief.tsx.
const separator = "\nEnd of Ocman history. Current user request:\n"

// Text is deliberately limited to visible conversation. Never transfer raw
// tool calls, credentials in command output, reasoning or attachment bytes.
// Enrich prefixes pending context to a direct send to the active binding. A
// send without text or images is left alone so validation can reject it.
func (a Segment) Enrich(binding, message string, images int) (string, bool) {
	if a.Pending == "" || binding != a.Binding || strings.TrimSpace(message) == "" && images == 0 {
		return message, false
	}
	return a.Pending + message, true
}

func prompt(d *platforms.SessionDetail) string {
	roles := map[string]string{}
	for _, msg := range d.Messages {
		var data struct{ Role string }
		if json.Unmarshal(msg.Data, &data) == nil {
			roles[msg.ID] = data.Role
		}
	}
	var lines []string
	remaining := 32000
	for i := len(d.Parts) - 1; i >= 0 && remaining > 100; i-- {
		p := d.Parts[i]
		role := roles[p.MessageID]
		if role != "user" && role != "assistant" {
			continue
		}
		var part struct {
			Type, Text         string
			Synthetic, Ignored bool
		}
		if json.Unmarshal(p.Data, &part) != nil || part.Type != "text" || part.Synthetic || part.Ignored || part.Text == "" {
			continue
		}
		text := part.Text
		// Earlier turns are already listed; forward only the request.
		if body, ok := strings.CutPrefix(text, prefix); ok {
			if _, request, ok := strings.Cut(body, separator); ok {
				text = request
			}
		}
		if text == "" {
			continue
		}
		for {
			raw, _ := json.Marshal([]string{role, text})
			if len(raw) < remaining {
				lines = append(lines, string(raw))
				remaining -= len(raw) + 1
				break
			}
			text = text[len(text)/2:]
		}
	}
	if len(lines) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString(prefix)
	for i := len(lines) - 1; i >= 0; i-- {
		b.WriteString(lines[i])
		b.WriteByte('\n')
	}
	b.WriteString(separator)
	return b.String()
}

// Merge pages newest-first by segment, keeping each page chronological.
// A resumed binding also contains earlier turns, excluded by Start.
func (m *Module) Merge(ctx context.Context, a Segment, d *platforms.SessionDetail, limit, offset, after int) error {
	if a.Root == "" {
		return nil
	}
	history, err := m.closed(ctx, a.Root)
	if err != nil {
		return err
	}
	activeCount := max(0, d.TotalMessages-a.Start)
	keep := max(0, activeCount-offset) + max(0, len(d.Messages)-min(limit, max(0, d.TotalMessages-offset)))
	if keep < len(d.Messages) {
		d.Messages = d.Messages[len(d.Messages)-keep:]
		ids := map[string]bool{}
		for _, msg := range d.Messages {
			ids[msg.ID] = true
		}
		parts := d.Parts[:0]
		for _, p := range d.Parts {
			if ids[p.MessageID] {
				parts = append(parts, p)
			}
		}
		d.Parts = parts
	}
	d.TotalMessages = activeCount
	skip := max(0, offset-activeCount)
	left := max(0, limit-max(0, activeCount-offset))
	for _, s := range history {
		if s.Seq <= after {
			break
		}
		count := int(s.End.Int64) - s.Start
		d.TotalMessages += count
		if skip >= count {
			skip -= count
			continue
		}
		if left == 0 {
			continue
		}
		n := min(count-skip, left)
		adapter, ok := m.Lookup(platforms.ID(s.Platform))
		if !ok {
			return platforms.ErrPlatformUnreachable
		}
		var total int
		if s.Binding == a.Binding {
			total = activeCount + a.Start
		} else {
			head, err := adapter.Session(ctx, s.Binding, 1, 0)
			if err != nil {
				return err
			}
			total = head.TotalMessages
		}
		if total < int(s.End.Int64) {
			return platforms.ErrHistoryUnavailable
		}
		page, err := adapter.Session(ctx, s.Binding, n, total-int(s.End.Int64)+skip)
		if err != nil {
			return err
		}
		// Native message IDs need only be unique within one execution.
		tag := fmt.Sprintf("segment%d_", s.Seq)
		for i := range page.Messages {
			page.Messages[i].ID = tag + page.Messages[i].ID
		}
		for i := range page.Parts {
			p := &page.Parts[i]
			p.MessageID = tag + p.MessageID
			p.ID = tag + p.ID
		}
		d.Messages = append(page.Messages, d.Messages...)
		d.Parts = append(page.Parts, d.Parts...)
		left -= n
		skip = 0
	}
	for i := range d.Messages {
		d.Messages[i].SessionID = a.Root
	}
	for i := range d.Parts {
		d.Parts[i].SessionID = a.Root
	}
	if d.Session != nil {
		d.Session.ID = a.Root
	}
	bindings := map[string]bool{a.Binding: true}
	for _, s := range history {
		bindings[s.Binding] = true
	}
	for i := range d.SessionTree {
		if d.SessionTree[i].ID == a.Binding {
			d.SessionTree[i].ID = a.Root
		}
		if bindings[d.SessionTree[i].ParentID] {
			d.SessionTree[i].ParentID = a.Root
		}
	}
	return nil
}
