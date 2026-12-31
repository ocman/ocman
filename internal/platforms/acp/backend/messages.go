package acpbackend

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	acp "github.com/coder/acp-go-sdk"
	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	acpexec "github.com/ocman/ocman/internal/platforms/acp"
	"github.com/ocman/ocman/internal/providerprotocol"
)

const maxTextBytes = 1 << 20
const maxMessagesPerTurn = 128

// maxLiveImageBytes bounds an inline image data URL emitted into the live
// event spool below providerprotocol.MaxEventBytes. Larger images still travel
// in the ACP prompt without being duplicated into the spool.
const maxLiveImageBytes = providerprotocol.MaxEventBytes / 2

type liveImage struct {
	index int
	img   platforms.ImageAttachment
}

type messageView struct {
	id, role, streamID, text, thought, model, finish string
	images                                           []liveImage
	created, completed                               int64
	native                                           bool
	covered                                          bool        // committed while ACP is still running
	stable                                           bool        // id is the one ingestion stores, see Agent.Replay
	parts                                            []*livePart // replaces text and thought in a stable answer
	// Streaming appends to these buffers; text and thought alias them.
	textBuf, thoughtBuf *strings.Builder
}

// appendStream appends text to the streamed value old, which buf extends in
// place unless buf no longer holds exactly old (a rejected chunk).
func appendStream(buf **strings.Builder, old, text string) string {
	if *buf == nil || (*buf).Len() != len(old) {
		*buf = new(strings.Builder)
		(*buf).Grow(len(old) + len(text))
		(*buf).WriteString(old)
	}
	(*buf).WriteString(text)
	return (*buf).String()
}

func event(kind string, props map[string]any) providerprotocol.Event {
	data, err := json.Marshal(props)
	if err != nil {
		panic(err)
	} // internal immutable event shapes
	return providerprotocol.Event{Type: kind, Properties: data}
}

func (m messageView) message(s *session) providerprotocol.Event {
	info := map[string]any{"id": m.id, "sessionID": s.id, "role": m.role,
		"time": &db.TimeInfo{Created: m.created, Completed: m.completed}}
	if m.finish != "" {
		info["finish"] = m.finish
	}
	if m.model != "" {
		info["modelID"] = m.model
	}
	return event("message.updated", map[string]any{"info": info})
}

func (m messageView) part(s *session, kind, value string) providerprotocol.Event {
	return event("message.part.updated", map[string]any{"part": map[string]any{
		"sessionID": s.id, "messageID": m.id, "id": m.id + ":" + kind, "type": kind, "text": value,
	}})
}

func (m messageView) imagePart(s *session, item liveImage) providerprotocol.Event {
	return event("message.part.updated", map[string]any{"part": map[string]any{
		"sessionID": s.id,
		"messageID": m.id,
		"id":        fmt.Sprintf("%s:image:%d", m.id, item.index),
		"type":      "file",
		"mime":      item.img.Mime,
		"url":       item.img.URL,
	}})
}

func (m messageView) upserts(s *session) []providerprotocol.Event {
	if m.covered {
		return nil
	}
	out := []providerprotocol.Event{m.message(s)}
	if m.text != "" {
		out = append(out, m.part(s, "text", m.text))
	}
	for _, item := range m.images {
		out = append(out, m.imagePart(s, item))
	}
	if m.thought != "" {
		out = append(out, m.part(s, "reasoning", m.thought))
	}
	for _, p := range m.parts {
		out = p.upsert(out, s, m.id)
	}
	return out
}

func removals(s *session, view []messageView) []providerprotocol.Event {
	events := make([]providerprotocol.Event, 0, len(view))
	for _, m := range view {
		if m.covered {
			continue
		}
		events = append(events, event("message.removed", map[string]any{"sessionID": s.id, "messageID": m.id}))
	}
	return events
}

// retractedView removes the live messages of a turn whose prompt never
// reached the agent, including a user message published only in part.
func (b *backend) retractedView(s *session, t *turn) []providerprotocol.Event {
	b.mu.Lock()
	defer b.mu.Unlock()
	view := []messageView{{id: b.userID(s, t)}}
	for _, m := range s.view {
		if m.id != view[0].id {
			view = append(view, m)
		}
	}
	return removals(s, view)
}

func (b *backend) publishUser(s *session, t *turn, text string, images ...liveImage) error {
	m := messageView{id: b.userID(s, t), role: "user", text: text, images: images, created: time.Now().UnixMilli(), stable: b.opts.Agent.Replay != nil}
	cost := m.cost(s)
	b.mu.Lock()
	fits := b.fitsLocked(s, t, cost)
	b.mu.Unlock()
	if !fits {
		return errSnapshotBudget
	}
	_, err := b.sup.PublishIf(nil, func(e providerprotocol.Event) {
		if e.Type == "message.updated" {
			b.mu.Lock()
			s.view = append(s.view, m)
			s.cost.live += cost
			b.mu.Unlock()
		}
	}, m.upserts(s)...)
	return err
}

func (b *backend) update(s *session, p acp.SessionNotification) error {
	if b.loadReplayed(s, p) {
		return nil
	}
	b.mu.Lock()
	// This also suppresses session/load replay before a turn is admitted.
	t := s.turn
	match := p.SessionId == acp.SessionId(s.id)
	b.mu.Unlock()
	if usage := p.Update.UsageUpdate; usage != nil && match {
		return acpexec.PublishUsage(string(p.SessionId), usage, b.sup.Publish)
	}
	if suggestions := p.Update.PromptSuggestionsUpdate; suggestions != nil && match && b.opts.MCP.PromptSuggestions() {
		acpexec.PublishPromptSuggestion(string(p.SessionId), suggestions, b.sup.Publish)
		return nil
	}
	if t == nil || !match {
		return nil
	}
	if r := b.opts.Agent.Replay; r != nil {
		u, shown := p.Update, true
		if r.Update != nil {
			u, shown = r.Update(p)
		}
		if !shown {
			return nil
		}
		return b.replayUpdate(s, t, u)
	}
	text, id, thought, ok := acpexec.TextChunk(p.Update)
	if !ok || text == "" {
		return nil
	}
	kind := "text"
	if thought {
		kind = "reasoning"
	}
	return b.chunk(s, t, kind, text, id)
}

func (b *backend) chunk(s *session, t *turn, kind, text string, id *string) error {
	err := b.appendChunk(s, t, kind, text, id)
	if err == nil {
		b.confirmLater(s, t, b.timings.confirmQuiet)
	}
	return err
}

func (b *backend) appendChunk(s *session, t *turn, kind, text string, id *string) error {
	t.content.Lock()
	defer t.content.Unlock()
	b.mu.Lock()
	if s.turn != t {
		b.mu.Unlock()
		return nil
	}
	streamID := ""
	if id != nil {
		streamID = *id
	}
	idx := len(s.view)
	if idx > 1 && !s.view[idx-1].covered && (streamID == "" || s.view[idx-1].streamID == "" || streamID == s.view[idx-1].streamID) {
		idx--
	}
	if idx >= maxMessagesPerTurn {
		b.mu.Unlock()
		return fmt.Errorf("too many messages in %s turn", b.opts.Agent.Name)
	}
	total := len(text)
	for _, m := range s.view {
		total += len(m.text) + len(m.thought)
	}
	if total > maxTextBytes {
		b.mu.Unlock()
		return fmt.Errorf("streaming limit exceeded in %s turn", b.opts.Agent.Name)
	}
	newMessage := idx == len(s.view)
	if newMessage && kind == "reasoning" && strings.TrimSpace(text) == "" {
		// The rest of reasoning that native history already replaced.
		b.mu.Unlock()
		return nil
	}
	m := messageView{id: fmt.Sprintf("%s:%d", t.prefix, t.messages+1), role: "assistant", streamID: streamID, created: time.Now().UnixMilli()}
	cost := jsonStringSize(text)
	if newMessage {
		cost += m.cost(s)
	} else {
		m = s.view[idx]
	}
	if m.streamID == "" {
		m.streamID = streamID
	}
	if !b.fitsLocked(s, t, cost) {
		b.mu.Unlock()
		return errSnapshotBudget
	}
	b.mu.Unlock()
	value, buf := &m.text, &m.textBuf
	if kind == "reasoning" {
		value, buf = &m.thought, &m.thoughtBuf
	}
	continuation := *value != ""
	*value = appendStream(buf, *value, text)
	var upsert providerprotocol.Event
	if continuation {
		upsert = event("message.part.delta", map[string]any{"sessionID": s.id, "messageID": m.id,
			"partID": m.id + ":" + kind, "field": "text", "delta": text})
	} else {
		upsert = m.part(s, kind, text)
	}
	events := []providerprotocol.Event{upsert}
	if newMessage {
		events = append([]providerprotocol.Event{m.message(s)}, events...)
	}
	// The transport orders updates for this session, and t.content serializes
	// chunks against confirmActive. Use non-barrier Publish for single-event
	// continuation deltas so streaming does not block other sessions.
	apply := func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		if newMessage {
			s.view = append(s.view, m)
			t.messages++
		} else {
			s.view[idx] = m
		}
		s.cost.live += cost
		s.updated = time.Now().UnixMilli()
	}
	if !newMessage {
		return b.sup.Publish(upsert, apply)
	}
	_, err := b.sup.PublishIf(func() bool {
		b.mu.Lock()
		defer b.mu.Unlock()
		return s.turn == t
	}, func(e providerprotocol.Event) {
		if e.Type == "message.updated" {
			return
		}
		apply()
	}, events...)
	return err
}

func (s *session) lifecycle() platforms.SessionLifecycle {
	result := platforms.SessionLifecycle{Status: s.status}
	if s.latest.id != "" {
		result.LatestMessageID, result.LatestMessageCreated, result.LatestMessageRole = s.latest.id, s.latest.created, s.latest.role
	}
	if n := len(s.view); n != 0 {
		m := s.view[n-1]
		result.LatestMessageID, result.LatestMessageCreated, result.LatestMessageRole = m.id, m.created, m.role
	}
	return result
}

func (b *backend) snapshot(_ context.Context, id string) ([]providerprotocol.Event, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	s := b.sessions[id]
	if s == nil {
		return nil, nil
	}
	var live []providerprotocol.Event
	for _, m := range s.view {
		live = append(live, m.upserts(s)...)
	}
	if s.status != "" {
		live = append(live, statusEvent(id, s.status))
	}
	// The snapshot cursor covers every retained turn, so each one is sent
	// whole. Admission keeps them within maxSnapshotBytes.
	var out []providerprotocol.Event
	for _, turn := range s.retained {
		for _, m := range turn.view {
			out = append(out, m.upserts(s)...)
		}
	}
	return append(out, live...), nil
}

// maxSnapshotBytes bounds a snapshot's message and status events below the
// adapter's 32 MiB response limit, leaving room for pending prompts. Prompts
// and chunks that would grow retained and live views past it are refused.
const maxSnapshotBytes = 24 << 20

var errSnapshotBudget = errors.New("turns awaiting native history exceed the snapshot limit")

// snapshotCost bounds the encoded size of a session's message views for the
// turn it was computed for. Removing a retained turn clears turn, so the next
// check recounts both figures.
type snapshotCost struct {
	turn           *turn
	retained, live int
}

// fitsLocked reports whether views growing by cost still fit a snapshot.
func (b *backend) fitsLocked(s *session, t *turn, cost int) bool {
	if s.cost.turn != t {
		s.cost = snapshotCost{turn: t}
		for _, turn := range s.retained {
			for _, m := range turn.view {
				s.cost.retained += m.cost(s)
			}
		}
		for _, m := range s.view {
			s.cost.live += m.cost(s)
		}
	}
	return s.cost.retained+s.cost.live+cost+statusCost <= maxSnapshotBytes
}

// statusCost bounds the snapshot's status event.
const statusCost = 256

// settleCost bounds what settlement adds to a message: completion time,
// finish reason, model and a native ID.
const settleCost = 512

// cost bounds the encoded size of m's snapshot events once settled.
func (m messageView) cost(s *session) int {
	text, thought, images := m.text, m.thought, m.images
	m.text, m.thought, m.images = "", "", nil
	size := encodedSize([]providerprotocol.Event{m.message(s), m.part(s, "text", ""), m.part(s, "reasoning", "")}) +
		jsonStringSize(text) + jsonStringSize(thought) + settleCost
	for _, item := range images {
		size += encodedSize([]providerprotocol.Event{m.imagePart(s, item)})
	}
	for _, p := range m.parts {
		size += p.cost(s, m.id)
	}
	return size
}

// jsonStringSize is an upper bound on the bytes encoding/json writes for the
// contents of s, excluding quotes.
func jsonStringSize(s string) int {
	n := 0
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		switch {
		case r == utf8.RuneError && size == 1, r < 0x20, r == '<', r == '>', r == '&', r == '\u2028', r == '\u2029':
			n += 6
		case r == '"', r == '\\':
			n += 2
		default:
			n += size
		}
		i += size
	}
	return n
}

// encodedSize is an upper bound on the JSON encoding of events.
func encodedSize(events []providerprotocol.Event) int {
	n := 0
	for _, ev := range events {
		n += len(ev.Type) + len(ev.Properties) + 32
	}
	return n
}
