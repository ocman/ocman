package acpbackend

import (
	"errors"
	"maps"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	acp "github.com/coder/acp-go-sdk"
	acpexec "github.com/ocman/ocman/internal/platforms/acp"
	"github.com/ocman/ocman/internal/providerprotocol"
)

// livePart is one ordered part of a stable message. It is replaced, never
// changed, once a view holds it.
type livePart struct {
	id   string // empty while the part is blank, which ingestion leaves out
	kind string
	text string
	buf  *strings.Builder
	// textCost is jsonStringSize(text), kept up to date by appendText so that a
	// chunk does not recount the whole part.
	textCost int
	// Tools and stored parts are published whole.
	whole   *providerprotocol.Event
	tool    acp.SessionUpdateToolCall
	created int64
}

func (p *livePart) event(s *session, messageID, text string) providerprotocol.Event {
	if p.whole != nil {
		return *p.whole
	}
	return event("message.part.updated", map[string]any{"part": map[string]any{
		"sessionID": s.id, "messageID": messageID, "id": p.id, "type": p.kind, "text": text,
	}})
}

func (p *livePart) upsert(out []providerprotocol.Event, s *session, messageID string) []providerprotocol.Event {
	if p.id == "" {
		return out
	}
	return append(out, p.event(s, messageID, p.text))
}

func (p *livePart) cost(s *session, messageID string) int {
	return encodedSize([]providerprotocol.Event{p.event(s, messageID, "")}) + p.textCost
}

func (p *livePart) appendText(text string) {
	// Recount from the last rune, which the chunk may complete.
	last := len(p.text)
	for i := last - 1; i >= 0 && i > last-utf8.UTFMax; i-- {
		if utf8.RuneStart(p.text[i]) {
			last = i
			break
		}
	}
	p.textCost -= jsonStringSize(p.text[last:])
	p.text = appendStream(&p.buf, p.text, text)
	p.textCost += jsonStringSize(p.text[last:])
}

// maxShownOutput bounds a tool's output in the live view when the whole part is
// too large for the event spool. Ingestion stores all of it.
const maxShownOutput = 64 << 10

// dataPart wraps a complete part, shortened if needed. It returns nil for a part
// that cannot be shown live.
func dataPart(s *session, messageID, id string, data map[string]any) *livePart {
	wrap := func() *livePart {
		part := maps.Clone(data)
		part["sessionID"], part["messageID"], part["id"] = s.id, messageID, id
		ev := event("message.part.updated", map[string]any{"part": part})
		if len(ev.Properties) > maxLiveImageBytes {
			return nil
		}
		return &livePart{id: id, whole: &ev}
	}
	p := wrap()
	state, _ := data["state"].(map[string]any)
	if p != nil || state == nil {
		return p
	}
	state, data = maps.Clone(state), maps.Clone(data)
	data["state"], state["metadata"] = state, map[string]any{}
	for _, key := range []string{"output", "error"} {
		if text, _ := state[key].(string); len(text) > maxShownOutput {
			state[key] = strings.ToValidUTF8(text[:maxShownOutput], "") + "\n…"
		}
	}
	if p = wrap(); p == nil {
		state["input"] = map[string]any{}
		p = wrap()
	}
	return p
}

// replayUpdate streams one update of the active turn, keeping text, reasoning
// and tools in order as acpexec.ReplayConverter does.
func (b *backend) replayUpdate(s *session, t *turn, u acp.SessionUpdate) error {
	t.content.Lock()
	defer t.content.Unlock()
	select {
	case <-t.returned:
		return nil
	default:
	}
	if !t.prompted { // still about the load before the turn
		return nil
	}
	switch {
	case u.ToolCall != nil:
		return b.replayTool(s, t, u.ToolCall.ToolCallId, func(tool *acp.SessionUpdateToolCall) { *tool = *u.ToolCall })
	case u.ToolCallUpdate != nil:
		return b.replayTool(s, t, u.ToolCallUpdate.ToolCallId, func(tool *acp.SessionUpdateToolCall) { acpexec.MergeToolCall(tool, u.ToolCallUpdate) })
	}
	text, stream, thought, ok := acpexec.TextChunk(u)
	if !ok || text == "" {
		return nil
	}
	kind := "text"
	if thought {
		kind = "reasoning"
	}
	return b.replayText(s, t, kind, text, stream)
}

// liveChange is a pending change to one message of the active turn's view.
type liveChange struct {
	index int
	added bool
	m     messageView // parts is a private copy
}

// changeLocked starts a change to the message that the stream continues.
func (b *backend) changeLocked(s *session, t *turn, stream string) (liveChange, error) {
	i := len(s.view) - 1
	if m := s.view[i]; m.role == "assistant" && (stream == "" || m.streamID == "" || m.streamID == stream) {
		if m.streamID == "" {
			m.streamID = stream
		}
		m.parts = slices.Clone(m.parts)
		return liveChange{index: i, m: m}, nil
	}
	if i+1 >= maxMessagesPerTurn {
		return liveChange{}, errors.New("too many messages in agent turn")
	}
	return liveChange{index: i + 1, added: true, m: messageView{id: acpexec.MessageID(s.id, t.first+i+1), role: "assistant",
		streamID: stream, created: time.Now().UnixMilli(), stable: true}}, nil
}

func (b *backend) replayText(s *session, t *turn, kind, text string, stream *string) error {
	b.mu.Lock()
	if s.turn != t || len(s.view) == 0 {
		b.mu.Unlock()
		return nil
	}
	total := len(text)
	for _, m := range s.view {
		total += len(m.text)
		for _, p := range m.parts {
			total += len(p.text)
		}
	}
	id := ""
	if stream != nil {
		id = *stream
	}
	change, err := b.changeLocked(s, t, id)
	b.mu.Unlock()
	if err != nil {
		return err
	}
	if total > maxTextBytes {
		return errors.New("streaming limit exceeded in agent turn")
	}
	m := &change.m
	next, cost := livePart{kind: kind}, 0
	if n := len(m.parts); n > 0 && m.parts[n-1].kind == kind {
		next, cost = *m.parts[n-1], -m.parts[n-1].cost(s, m.id)
		m.parts = m.parts[:n-1]
	}
	next.appendText(text)
	var events []providerprotocol.Event
	switch {
	case next.id != "":
		events = append(events, event("message.part.delta", map[string]any{"sessionID": s.id, "messageID": m.id,
			"partID": next.id, "field": "text", "delta": text}))
	case kind == "text" || strings.TrimSpace(next.text) != "":
		n := 0
		for _, p := range m.parts {
			if p.kind == kind && p.id != "" {
				n++
			}
		}
		next.id = acpexec.PartID(m.id, kind, n)
		events = next.upsert(events, s, m.id)
	}
	m.parts = append(m.parts, &next)
	cost += next.cost(s, m.id)
	if fits, err := b.publishChange(s, t, change, cost, events); err != nil || fits {
		return err
	}
	return errSnapshotBudget
}

// replayTool shows a tool call. One that is too large for the live view is
// left out until ingestion stores it, rather than failing the turn.
func (b *backend) replayTool(s *session, t *turn, call acp.ToolCallId, merge func(*acp.SessionUpdateToolCall)) error {
	b.mu.Lock()
	if s.turn != t || len(s.view) == 0 {
		b.mu.Unlock()
		return nil
	}
	var change liveChange
	at := -1
	for i, m := range s.view {
		if n := slices.IndexFunc(m.parts, func(p *livePart) bool { return p.kind == "tool" && call != "" && p.tool.ToolCallId == call }); n >= 0 {
			m.parts = slices.Clone(m.parts)
			change, at = liveChange{index: i, m: m}, n
		}
	}
	if at < 0 {
		var err error
		if change, err = b.changeLocked(s, t, ""); err != nil {
			b.mu.Unlock()
			return err
		}
	}
	b.mu.Unlock()
	m := &change.m
	old, cost := &livePart{tool: acp.SessionUpdateToolCall{ToolCallId: call}, created: time.Now().UnixMilli()}, 0
	if at < 0 {
		at = len(m.parts)
		m.parts = append(m.parts, old)
	} else {
		old = m.parts[at]
		cost = -old.cost(s, m.id)
	}
	tool := old.tool
	merge(&tool)
	id, callID := acpexec.ToolPartID(m.id, call, at)
	next := dataPart(s, m.id, id, acpexec.ToolCallPart(tool, callID, old.created))
	if next == nil {
		return nil
	}
	next.kind, next.tool, next.created = "tool", tool, old.created
	m.parts[at] = next
	_, err := b.publishChange(s, t, change, cost+next.cost(s, m.id), next.upsert(nil, s, m.id))
	return err
}

// publishChange publishes events and applies change with them. It reports false
// when the view would no longer fit a snapshot. cost is that of the parts.
func (b *backend) publishChange(s *session, t *turn, change liveChange, cost int, events []providerprotocol.Event) (bool, error) {
	if change.added {
		cost = change.m.cost(s)
		events = append([]providerprotocol.Event{change.m.message(s)}, events...)
	}
	b.mu.Lock()
	fits := b.fitsLocked(s, t, cost)
	b.mu.Unlock()
	if !fits {
		return false, nil
	}
	apply := func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		if change.added {
			s.view = append(s.view, change.m)
		} else {
			s.view[change.index] = change.m
		}
		s.cost.live += cost
		s.updated = time.Now().UnixMilli()
	}
	switch len(events) {
	case 0:
		apply()
		return true, nil
	case 1:
		// Not a barrier, so streaming does not block other sessions.
		return true, b.sup.Publish(events[0], apply)
	}
	n := 0
	_, err := b.sup.PublishIf(func() bool {
		b.mu.Lock()
		defer b.mu.Unlock()
		return s.turn == t
	}, func(providerprotocol.Event) {
		if n++; n == len(events) {
			apply()
		}
	}, events...)
	return true, err
}
