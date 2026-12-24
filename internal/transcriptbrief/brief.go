// Package transcriptbrief turns stored conversations into bounded quoted data
// for another model: platform switch briefs and side questions share it.
package transcriptbrief

import (
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
)

// Item is one message of a brief.
type Item struct{ Role, Text string }

// Line quotes the item as one JSON array, so its text cannot end the block.
func (h Item) Line() string {
	data, _ := json.Marshal([2]string{h.Role, h.Text})
	return string(data) + "\n"
}

// size is len(h.Line()) without building it.
func (h Item) size() int { return len(`["",""]`) + 1 + jsonLen(h.Role) + jsonLen(h.Text) }

// Excerpt preserves both ends of oversized text, on rune boundaries, and
// accounts for JSON escaping. It returns "" when nothing useful fits in room.
func (h Item) Excerpt(room int) string {
	if room < 48 {
		return ""
	}
	for n := min(room/2, len(h.Text)/2); n > 0; n = n * 3 / 4 {
		line := Item{h.Role, ends(h.Text, n, n)}.Line()
		if len(line) <= room {
			return line
		}
	}
	return ""
}

// Shorten keeps both ends of text longer than limit bytes.
func Shorten(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	return ends(text, limit/2, limit/2)
}

// ShortenJSON keeps both ends of text whose JSON encoding is longer than limit bytes.
func ShortenJSON(text string, limit int) string {
	if jsonLen(text) <= limit {
		return text
	}
	for n := min(limit, len(text)) / 2; n > 0; n = n * 3 / 4 {
		if short := ends(text, n, n); jsonLen(short) <= limit {
			return short
		}
	}
	return ""
}

// jsonLen is the size of text inside the quotes json.Marshal gives it.
func jsonLen(text string) int {
	n := 0
	for i := 0; i < len(text); {
		c := text[i]
		if c < utf8.RuneSelf {
			i++
			switch {
			case c == '"' || c == '\\' || c == '\b' || c == '\f' || c == '\n' || c == '\r' || c == '\t':
				n += 2
			case c < ' ' || c == '<' || c == '>' || c == '&':
				n += 6
			default:
				n++
			}
			continue
		}
		r, size := utf8.DecodeRuneInString(text[i:])
		i += size
		// An invalid byte is written as U+FFFD, which some Go versions escape.
		if r == '\u2028' || r == '\u2029' || r == utf8.RuneError && size == 1 {
			size = 6
		}
		n += size
	}
	return n
}

func ends(text string, head, tail int) string {
	start, end := head, len(text)-tail
	for start > 0 && !utf8.RuneStart(text[start]) {
		start--
	}
	for end < len(text) && !utf8.RuneStart(text[end]) {
		end++
	}
	return text[:start] + " … [excerpt] … " + text[end:]
}

// Tool is the part of a tool call a brief can describe.
type Tool struct {
	Name, Status string
	state        json.RawMessage
}

// ToolDetail is what a call was given and what it returned.
type ToolDetail struct{ Input, Output, Error string }

// Detail decodes the call's input and result, which can be large. Ask only for
// the calls that quote them.
func (t Tool) Detail() ToolDetail {
	var state struct {
		Input         json.RawMessage
		Output, Error any
	}
	if json.Unmarshal(t.state, &state) != nil {
		return ToolDetail{}
	}
	return ToolDetail{string(state.Input), plain(state.Output), plain(state.Error)}
}

// ToolStatus describes a tool call without revealing its input or output.
func ToolStatus(t Tool) string {
	switch t.Status {
	case "completed", "error", "running":
		return "[Tool status: " + t.Status + "]"
	}
	return ""
}

// Options selects what Items includes.
type Options struct {
	// Tool describes one assistant tool call; "" leaves it out.
	Tool func(Tool) string
	// Text rewrites a text part, for example to drop an embedded brief.
	Text func(db.Message, string) string
}

// Items groups parts by message so budgeting keeps turns readable.
func Items(d *platforms.SessionDetail, opts Options) []Item {
	messages := map[string]db.Message{}
	roles := map[string]string{}
	for _, msg := range d.Messages {
		messages[msg.ID] = msg
		var data struct{ Role string }
		if json.Unmarshal(msg.Data, &data) == nil {
			roles[msg.ID] = data.Role
		}
	}
	texts := map[string][]string{}
	for _, p := range d.Parts {
		role := roles[p.MessageID]
		if role != "user" && role != "assistant" {
			continue
		}
		var part struct {
			Type, Text, Tool   string
			Synthetic, Ignored bool
			State              toolState
		}
		if json.Unmarshal(p.Data, &part) != nil || part.Synthetic || part.Ignored {
			continue
		}
		var text string
		switch {
		case part.Type == "tool" && role == "assistant" && opts.Tool != nil:
			text = opts.Tool(Tool{Name: part.Tool, Status: part.State.status, state: part.State.raw})
		case part.Type == "text":
			text = part.Text
			if opts.Text != nil {
				text = opts.Text(messages[p.MessageID], text)
			}
		}
		if text != "" {
			texts[p.MessageID] = append(texts[p.MessageID], text)
		}
	}
	var items []Item
	for _, msg := range d.Messages {
		if parts := texts[msg.ID]; len(parts) > 0 {
			items = append(items, Item{roles[msg.ID], strings.Join(parts, "\n")})
		}
	}
	return items
}

// toolState reads a call's status and keeps the rest undecoded, borrowing the
// part's bytes instead of copying them.
type toolState struct {
	status string
	raw    json.RawMessage
}

func (s *toolState) UnmarshalJSON(data []byte) error {
	var state struct{ Status string }
	if err := json.Unmarshal(data, &state); err != nil {
		return err
	}
	s.status, s.raw = state.Status, data
	return nil
}

func plain(v any) string {
	switch v := v.(type) {
	case nil:
		return ""
	case string:
		return v
	}
	data, _ := json.Marshal(v)
	return string(data)
}

// Render fits items in budget bytes between prefix and separator. It keeps the
// first request and the newest messages, and reports what it left out.
func Render(items []Item, budget int, notes []string, prefix, separator string) string {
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
	first := -1
	for i, item := range items {
		if item.Role == "user" {
			first = i
			break
		}
	}
	// Reserve space for the coverage notice only when the full set won't fit.
	// Measure first: most of a long history is dropped, so don't encode it.
	used := 0
	sizes := make([]int, len(items))
	for i, item := range items {
		sizes[i] = item.size()
		used += sizes[i]
	}
	lines := make([]string, len(items))
	if used <= room {
		for i, item := range items {
			lines[i] = item.Line()
		}
	} else {
		room -= 48
		// Only the first request and latest message may be excerpted.
		if first >= 0 && first < len(items)-1 {
			if sizes[first] > room/2 {
				lines[first] = items[first].Excerpt(room / 2)
			} else {
				lines[first] = items[first].Line()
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
			if sizes[i] <= room {
				lines[i] = items[i].Line()
			} else if i == len(lines)-1 {
				lines[i] = items[i].Excerpt(room)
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
