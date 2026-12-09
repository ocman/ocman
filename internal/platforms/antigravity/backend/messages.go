package backend

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	acp "github.com/coder/acp-go-sdk"
	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/providerprotocol"
)

const maxTextBytes = 1 << 20
const maxMessagesPerTurn = 128

type messageView struct {
	id, role, streamID, text, thought, model, finish string
	created, completed                               int64
	native                                           bool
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

func (m messageView) upserts(s *session) []providerprotocol.Event {
	out := []providerprotocol.Event{m.message(s)}
	if m.text != "" {
		out = append(out, m.part(s, "text", m.text))
	}
	if m.thought != "" {
		out = append(out, m.part(s, "reasoning", m.thought))
	}
	return out
}

func removals(s *session, view []messageView) []providerprotocol.Event {
	events := make([]providerprotocol.Event, 0, len(view))
	for _, m := range view {
		events = append(events, event("message.removed", map[string]any{"sessionID": s.id, "messageID": m.id}))
	}
	return events
}

// retractedView removes the live messages of a turn whose prompt never
// reached agy, including a user message published only in part.
func (b *backend) retractedView(s *session, t *turn) []providerprotocol.Event {
	b.mu.Lock()
	defer b.mu.Unlock()
	view := []messageView{{id: t.prefix + ":user"}}
	for _, m := range s.view {
		if m.id != view[0].id {
			view = append(view, m)
		}
	}
	return removals(s, view)
}

func (b *backend) publishUser(s *session, t *turn, text string) error {
	m := messageView{id: t.prefix + ":user", role: "user", text: text, created: time.Now().UnixMilli()}
	_, err := b.sup.PublishIf(nil, func(e providerprotocol.Event) {
		if e.Type == "message.part.updated" {
			b.mu.Lock()
			s.view = append(s.view, m)
			b.mu.Unlock()
		}
	}, m.upserts(s)...)
	return err
}

func (b *backend) update(s *session, p acp.SessionNotification) error {
	b.mu.Lock()
	// This also suppresses session/load replay before a turn is admitted.
	t := s.turn
	match := p.SessionId == acp.SessionId(s.id)
	b.mu.Unlock()
	if t == nil || !match {
		return nil
	}
	var text, kind string
	var id *string
	switch {
	case p.Update.AgentMessageChunk != nil && p.Update.AgentMessageChunk.Content.Text != nil:
		u := p.Update.AgentMessageChunk
		text, kind, id = u.Content.Text.Text, "text", u.MessageId
	case p.Update.AgentThoughtChunk != nil && p.Update.AgentThoughtChunk.Content.Text != nil:
		u := p.Update.AgentThoughtChunk
		text, kind, id = u.Content.Text.Text, "reasoning", u.MessageId
	default:
		return nil
	}
	if text == "" {
		return nil
	}
	return b.chunk(s, t, kind, text, id)
}

func (b *backend) chunk(s *session, t *turn, kind, text string, id *string) error {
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
	if idx > 1 && (streamID == "" || s.view[idx-1].streamID == "" || streamID == s.view[idx-1].streamID) {
		idx--
	}
	if idx >= maxMessagesPerTurn {
		b.mu.Unlock()
		return errors.New("too many messages in Antigravity turn")
	}
	total := len(text)
	for _, m := range s.view {
		total += len(m.text) + len(m.thought)
	}
	if total > maxTextBytes {
		b.mu.Unlock()
		return errors.New("streaming limit exceeded in Antigravity turn")
	}
	newMessage := idx == len(s.view)
	m := messageView{id: fmt.Sprintf("%s:%d", t.prefix, idx), role: "assistant", streamID: streamID, created: time.Now().UnixMilli()}
	if !newMessage {
		m = s.view[idx]
	}
	if m.streamID == "" {
		m.streamID = streamID
	}
	b.mu.Unlock()
	value := &m.text
	if kind == "reasoning" {
		value = &m.thought
	}
	old := *value
	*value += text
	upsert := m.part(s, kind, *value)
	if old != "" {
		upsert = event("message.part.delta", map[string]any{"sessionID": s.id, "messageID": m.id,
			"partID": m.id + ":" + kind, "field": "text", "delta": text})
	}
	events := []providerprotocol.Event{upsert}
	if newMessage {
		events = append([]providerprotocol.Event{m.message(s)}, events...)
	}
	// The transport orders updates for this session. A snapshot only sees a
	// chunk once its initializer/delta is durably published.
	_, err := b.sup.PublishIf(func() bool {
		b.mu.Lock()
		defer b.mu.Unlock()
		return s.turn == t
	}, func(e providerprotocol.Event) {
		if e.Type == "message.updated" {
			return
		}
		b.mu.Lock()
		defer b.mu.Unlock()
		if newMessage {
			s.view = append(s.view, m)
		} else {
			s.view[idx] = m
		}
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
	var out []providerprotocol.Event
	for _, record := range s.retained {
		for _, m := range record.view {
			out = append(out, m.upserts(s)...)
		}
	}
	for _, m := range s.view {
		out = append(out, m.upserts(s)...)
	}
	if s.status != "" {
		out = append(out, statusEvent(id, s.status))
	}
	return out, nil
}
