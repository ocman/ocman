package codexprovider

import (
	"encoding/json"
	"unicode/utf8"

	log "github.com/sirupsen/logrus"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/providerprotocol"
	"github.com/ocman/ocman/internal/providersupervisor"
)

// Keep every encoded upsert below the event size limit, including JSON escaping.
// A large structured payload becomes an explicit error instead of disappearing.
func boundedEvent(id, key, typ string, props any) providerprotocol.Event {
	event, _ := boundEvent(id, key, typ, props)
	return event
}

func boundEvent(id, key, typ string, props any) (event providerprotocol.Event, truncated bool) {
	data, _ := json.Marshal(props)
	if len(data) > providerprotocol.MaxEventBytes/2 {
		truncated = true
		var object map[string]any
		_ = json.Unmarshal(data, &object)
		boundStrings(object)
		data, _ = json.Marshal(object)
		if len(data) > providerprotocol.MaxEventBytes/2 {
			if part, ok := object["part"].(map[string]any); ok {
				object["part"] = map[string]any{"id": part["id"], "messageID": part["messageID"], "sessionID": id,
					"type": "text", "text": "[Codex output truncated: structured item exceeds event size limit]"}
			} else {
				object["info"] = map[string]any{"id": key[2:], "sessionID": id, "role": "assistant",
					"error": map[string]any{"name": "UnknownError", "data": map[string]any{"message": "Codex output truncated: message exceeds event size limit"}}}
			}
			data, _ = json.Marshal(object)
		}
	}
	return providerprotocol.Event{Type: typ, Properties: data}, truncated
}

func boundStrings(value any) {
	const limit = 256 << 10
	switch v := value.(type) {
	case map[string]any:
		for k, child := range v {
			if text, ok := child.(string); ok && len(text) > limit {
				end := limit
				for !utf8.ValidString(text[:end]) {
					end--
				}
				v[k] = text[:end] + "\n[Codex output truncated]"
			} else {
				boundStrings(child)
			}
		}
	case []any:
		for i, child := range v {
			if text, ok := child.(string); ok && len(text) > limit {
				v[i] = "[Codex output truncated]"
			} else {
				boundStrings(child)
			}
		}
	}
}

// emit publishes an event and records it in the session's view under key.
func (b *backend) emit(id, key, typ string, props any) error {
	event := boundedEvent(id, key, typ, props)
	return b.sup.Publish(event, func() { b.apply(id, key, event) })
}

// publishPart publishes a part whole when it is new or done, and only the text
// added to the published version while it streams.
func (b *backend) publishPart(id string, part map[string]any) error {
	key := "p:" + part["id"].(string)
	event, truncated := boundEvent(id, key, "message.part.updated", map[string]any{"part": part})
	entry := viewEntry{key: key, event: event}
	if !truncated { // a delta could not extend a truncated part
		entry.part = providersupervisor.StreamedPart(part)
	}
	if entry.part == nil {
		return b.sup.Publish(event, func() { b.applyEntry(id, entry) })
	}
	published := func() map[string]any {
		b.mu.Lock()
		defer b.mu.Unlock()
		return b.sessionLocked(id).viewPart(key)
	}
	return b.sup.PublishPart(event, part, published, func(delta bool) { b.applyPart(id, entry, delta) })
}

// applyPart records a published part. A delta whose part left the view
// meanwhile keeps it out, so the next chunk publishes the part whole.
func (b *backend) applyPart(id string, entry viewEntry, delta bool) {
	if !delta {
		b.applyEntry(id, entry)
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if s := b.sessionLocked(id); s.viewPart(entry.key) != nil {
		s.record(entry)
	}
}

// settle ends the turn admitted as admission, unless it already ended or a
// later one runs: its terminal status, unless done, then the idle edge.
func (b *backend) settle(id string, status db.SessionStatus, admission uint64) {
	var events []providerprotocol.Event
	if status != db.StatusDone {
		props, _ := json.Marshal(map[string]any{"sessionID": id, "status": map[string]any{"type": status}})
		events = append(events, providerprotocol.Event{Type: "session.status", Properties: props})
	}
	props, _ := json.Marshal(map[string]any{"sessionID": id})
	events = append(events, providerprotocol.Event{Type: "session.idle", Properties: props})
	_, err := b.sup.PublishIf(func() bool {
		b.mu.Lock()
		defer b.mu.Unlock()
		s := b.sessions[id]
		return s != nil && s.running && s.accepted == admission
	}, func(e providerprotocol.Event) { b.apply(id, "", e) }, events...)
	if err != nil { // these events are small and valid: only an exhausted sequence refuses them
		log.WithError(err).WithField("native_session_id", id).Error("codex: a turn's end was refused")
	}
}
