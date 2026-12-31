package acpexec

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	acp "github.com/coder/acp-go-sdk"
	"github.com/ocman/ocman/internal/db"
)

// ReplayConverter folds ACP session/update notifications (such as those
// replayed during session/load) into Ocman's canonical v1 messages and parts.
type ReplayConverter struct {
	sessionID string
	baseTime  int64
	title     string
	updatedAt int64
	messages  []*replayMessage
	tools     map[acp.ToolCallId]*replayPart
	originID  string
	originAt  int64
	ended     bool
	literal   bool
}

type replayMessage struct {
	role     string
	streamID string
	parts    []*replayPart
	created  int64 // agent-reported time of the first and last update, or 0
	updated  int64
}

type replayPart struct {
	kind string // "text", "reasoning", "tool", "image"
	text strings.Builder
	tool acp.SessionUpdateToolCall
	mime string // image; text holds the data URL
}

// NewReplayConverter creates a converter for one session's replayed updates.
// baseTime is the fallback timestamp in Unix milliseconds when updates carry
// no timestamp of their own.
func NewReplayConverter(sessionID string, baseTime int64) *ReplayConverter {
	return &ReplayConverter{
		sessionID: sessionID,
		baseTime:  baseTime,
		tools:     map[acp.ToolCallId]*replayPart{},
	}
}

// SetOrigin supplies the message ID and time (Unix milliseconds) of the next
// applied update, for agents that report them outside the standard fields. The
// ID is used only when the update carries none. Zero values mean unknown.
func (c *ReplayConverter) SetOrigin(messageID string, created int64) {
	c.originID, c.originAt = messageID, created
}

// KeepPrompts leaves the text of user messages as it is, for a source that never
// wraps a prompt in a <USER_REQUEST> envelope. A user can type one.
func (c *ReplayConverter) KeepPrompts() { c.literal = true }

// End marks the history as complete. Later updates are the agent's live state,
// so only the session's title and time are still read from them.
func (c *ReplayConverter) End() { c.ended = true }

// Apply folds one ACP SessionUpdate into the converter.
func (c *ReplayConverter) Apply(u acp.SessionUpdate) {
	if c.ended && u.SessionInfoUpdate == nil {
		return
	}
	switch {
	case u.UserMessageChunk != nil:
		content := u.UserMessageChunk.Content
		text := contentBlockText(content)
		if text == "" && content.Text != nil {
			return
		}
		// A prompt without text still separates the answers around it.
		m := c.ensureMessage("user", derefString((*string)(u.UserMessageChunk.MessageId)))
		if image := content.Image; image != nil && image.Data != "" {
			p := &replayPart{kind: "image", mime: image.MimeType}
			p.text.WriteString("data:" + image.MimeType + ";base64," + image.Data)
			m.parts = append(m.parts, p)
		}
		if text == "" {
			return
		}
		c.appendTextPart(m, "text", text)
	case u.AgentMessageChunk != nil:
		text := contentBlockText(u.AgentMessageChunk.Content)
		if text == "" {
			return
		}
		m := c.ensureMessage("assistant", derefString((*string)(u.AgentMessageChunk.MessageId)))
		c.appendTextPart(m, "text", text)
	case u.AgentThoughtChunk != nil:
		text := contentBlockText(u.AgentThoughtChunk.Content)
		if text == "" {
			return
		}
		m := c.ensureMessage("assistant", derefString((*string)(u.AgentThoughtChunk.MessageId)))
		c.appendTextPart(m, "reasoning", text)
	case u.ToolCall != nil:
		tc := *u.ToolCall
		if existing := c.tools[tc.ToolCallId]; existing != nil {
			existing.tool = tc
			return
		}
		m := c.ensureMessage("assistant", "")
		p := &replayPart{kind: "tool", tool: tc}
		m.parts = append(m.parts, p)
		if tc.ToolCallId != "" {
			c.tools[tc.ToolCallId] = p
		}
	case u.ToolCallUpdate != nil:
		upd := u.ToolCallUpdate
		p := c.tools[upd.ToolCallId]
		if p == nil {
			m := c.ensureMessage("assistant", "")
			p = &replayPart{kind: "tool", tool: acp.SessionUpdateToolCall{ToolCallId: upd.ToolCallId}}
			m.parts = append(m.parts, p)
			if upd.ToolCallId != "" {
				c.tools[upd.ToolCallId] = p
			}
		}
		MergeToolCall(&p.tool, upd)
	case u.SessionInfoUpdate != nil:
		if title, _ := u.SessionInfoUpdate.Title.Value(); title != "" {
			c.title = title
		}
		if updatedAt, _ := u.SessionInfoUpdate.UpdatedAt.Value(); updatedAt != "" {
			if ts, ok := parseACPTime(updatedAt); ok {
				c.updatedAt = ts
			}
		}
	}
}

func (c *ReplayConverter) ensureMessage(role, streamID string) *replayMessage {
	if streamID == "" {
		streamID = c.originID
	}
	m := c.findMessage(role, streamID)
	if c.originAt > 0 {
		if m.created == 0 {
			m.created = c.originAt
		}
		m.updated = max(m.updated, c.originAt)
	}
	return m
}

func (c *ReplayConverter) findMessage(role, streamID string) *replayMessage {
	if n := len(c.messages); n > 0 {
		last := c.messages[n-1]
		if last.role == role && (streamID == "" || last.streamID == "" || last.streamID == streamID) {
			if last.streamID == "" {
				last.streamID = streamID
			}
			return last
		}
	}
	m := &replayMessage{role: role, streamID: streamID}
	c.messages = append(c.messages, m)
	return m
}

func (c *ReplayConverter) appendTextPart(m *replayMessage, kind, text string) {
	if n := len(m.parts); n > 0 && m.parts[n-1].kind == kind {
		m.parts[n-1].text.WriteString(text)
		return
	}
	p := &replayPart{kind: kind}
	p.text.WriteString(text)
	m.parts = append(m.parts, p)
}

// Len is the number of messages so far, including ones Build leaves out for
// having no content. The next message gets MessageID(sessionID, Len()).
func (c *ReplayConverter) Len() int { return len(c.messages) }

// MessageID is the stored ID of the message at index in a session's replay.
func MessageID(sessionID string, index int) string {
	return fmt.Sprintf("%s:acp:%d", sessionID, index)
}

// PartID is the stored ID of a message's nth non-empty part of kind "text" or
// "reasoning".
func PartID(messageID, kind string, n int) string {
	if n == 0 {
		return messageID + ":" + kind
	}
	return fmt.Sprintf("%s:%s:%d", messageID, kind, n)
}

// ImagePartID is the stored ID of a message's nth image.
func ImagePartID(messageID string, n int) string {
	return fmt.Sprintf("%s:image:%d", messageID, n)
}

// ToolPartID returns the stored ID and call ID of a tool call at position in a
// message, counting every part.
func ToolPartID(messageID string, call acp.ToolCallId, position int) (partID, callID string) {
	callID = string(call)
	if callID == "" {
		callID = fmt.Sprintf("%s:tool:%d", messageID, position)
	}
	return fmt.Sprintf("%s:tool:%s", messageID, callID), callID
}

// Build materializes the replayed updates into canonical v1 messages and parts,
// along with any updated title or timestamp reported via SessionInfoUpdate.
func (c *ReplayConverter) Build() ([]db.Message, []db.Part, string, int64) {
	base := c.baseTime
	if base <= 0 && c.updatedAt > 0 {
		base = c.updatedAt
	}
	if base <= 0 {
		base = time.Now().UnixMilli()
	}
	// Space synthetic timestamps monotonically up to base so ordering is stable
	// and never exceeds the session's last updated time.
	start := base - int64(len(c.messages))
	if start < 1 {
		start = 1
	}
	messages := make([]db.Message, 0, len(c.messages))
	parts := make([]db.Part, 0, len(c.messages)*2)
	previous := int64(0)
	for i, m := range c.messages {
		ts := start + int64(i)
		if m.created > 0 {
			ts = m.created
		} else if c.timed() {
			ts = previous + 1
		}
		// Times order messages, so equal or reversed ones must still increase.
		ts = max(ts, previous+1)
		previous = ts
		msgID := MessageID(c.sessionID, i)
		builtParts := make([]db.Part, 0, len(m.parts))
		textCount, reasonCount, imageCount := 0, 0, 0
		for j, p := range m.parts {
			switch p.kind {
			case "text":
				text := p.text.String()
				if m.role == "user" && !c.literal {
					text = unwrapUserRequest(text)
				}
				if text == "" {
					continue
				}
				partID := PartID(msgID, "text", textCount)
				textCount++
				data, err := json.Marshal(map[string]any{"type": "text", "text": text})
				if err != nil {
					continue
				}
				builtParts = append(builtParts, db.Part{ID: partID, MessageID: msgID, SessionID: c.sessionID, TimeCreated: ts, Data: data})
			case "reasoning":
				text := p.text.String()
				if strings.TrimSpace(text) == "" {
					continue
				}
				partID := PartID(msgID, "reasoning", reasonCount)
				reasonCount++
				data, err := json.Marshal(map[string]any{"type": "reasoning", "text": text, "time": map[string]any{"start": ts, "end": ts}})
				if err != nil {
					continue
				}
				builtParts = append(builtParts, db.Part{ID: partID, MessageID: msgID, SessionID: c.sessionID, TimeCreated: ts, Data: data})
			case "image":
				partID := ImagePartID(msgID, imageCount)
				imageCount++
				data, err := json.Marshal(map[string]any{"type": "file", "mime": p.mime, "url": p.text.String()})
				if err != nil {
					continue
				}
				builtParts = append(builtParts, db.Part{ID: partID, MessageID: msgID, SessionID: c.sessionID, TimeCreated: ts, Data: data})
			case "tool":
				partID, callID := ToolPartID(msgID, p.tool.ToolCallId, j)
				data, err := json.Marshal(ToolCallPart(p.tool, callID, ts))
				if err != nil {
					continue
				}
				builtParts = append(builtParts, db.Part{ID: partID, MessageID: msgID, SessionID: c.sessionID, TimeCreated: ts, Data: data})
			}
		}
		if len(builtParts) == 0 {
			continue
		}
		md := db.MessageData{Role: m.role, Time: &db.TimeInfo{Created: ts}}
		if m.role == "assistant" {
			md.Time.Completed = max(ts, m.updated)
			md.Finish = "stop"
		}
		msgData, err := json.Marshal(md)
		if err != nil {
			continue
		}
		messages = append(messages, db.Message{ID: msgID, SessionID: c.sessionID, TimeCreated: ts, Data: msgData})
		parts = append(parts, builtParts...)
	}
	return messages, parts, c.title, c.updatedAt
}

// timed reports whether the agent supplied the first message's time, which
// makes its times usable for the whole conversation.
func (c *ReplayConverter) timed() bool {
	return len(c.messages) > 0 && c.messages[0].created > 0
}

// MergeToolCall applies an ACP SessionToolCallUpdate to tool in place. A null
// member leaves the stored value unchanged, as ACP v1 specifies.
func MergeToolCall(tool *acp.SessionUpdateToolCall, update *acp.SessionToolCallUpdate) {
	if v, ok := update.Title.Value(); ok {
		tool.Title = v
	}
	if v, ok := update.Kind.Value(); ok {
		tool.Kind = v
	}
	if v, ok := update.Status.Value(); ok {
		tool.Status = v
	}
	if v, ok := update.RawInput.Value(); ok {
		tool.RawInput = v
	}
	if v, ok := update.RawOutput.Value(); ok {
		tool.RawOutput = v
	}
	if v, ok := update.Content.Value(); ok {
		tool.Content = v
	}
	if v, ok := update.Locations.Value(); ok {
		tool.Locations = v
	}
}

// ToolCallPart converts an ACP tool call into Ocman's v1 tool part payload.
func ToolCallPart(tool acp.SessionUpdateToolCall, callID string, ts int64) map[string]any {
	name := mapToolKind(tool.Kind)
	input := normalizeToolInput(decodeRaw(tool.RawInput), tool.Locations)
	output := extractToolOutput(tool.Content, decodeRaw(tool.RawOutput))
	title := tool.Title
	state := map[string]any{
		"input":    input,
		"title":    title,
		"metadata": map[string]any{},
		"time":     map[string]any{"start": ts},
	}
	switch tool.Status {
	case acp.ToolCallStatusCompleted:
		state["status"] = "completed"
		state["output"] = output
		state["metadata"].(map[string]any)["output"] = output
		state["time"].(map[string]any)["end"] = ts
	case acp.ToolCallStatusFailed:
		state["status"] = "error"
		state["error"] = output
		state["time"].(map[string]any)["end"] = ts
	default:
		state["status"] = "running"
		if output != "" {
			state["output"] = output
		}
	}
	return map[string]any{
		"type":   "tool",
		"tool":   name,
		"callID": callID,
		"state":  state,
	}
}

func mapToolKind(kind acp.ToolKind) string {
	switch kind {
	case acp.ToolKindRead:
		return "read"
	case acp.ToolKindEdit:
		return "edit"
	case acp.ToolKindExecute:
		return "bash"
	case acp.ToolKindSearch:
		return "grep"
	case acp.ToolKindFetch:
		return "webfetch"
	case acp.ToolKindDelete, acp.ToolKindMove, acp.ToolKindThink, acp.ToolKindSwitchMode, acp.ToolKindOther:
		return string(kind)
	default:
		if kind != "" {
			return string(kind)
		}
		return "tool"
	}
}

func normalizeToolInput(raw any, locations []acp.ToolCallLocation) map[string]any {
	out := map[string]any{}
	if m, ok := raw.(map[string]any); ok {
		for k, v := range m {
			out[k] = decodeMaybeJSON(v)
		}
	} else if raw != nil {
		out["input"] = decodeMaybeJSON(raw)
	}
	if _, ok := out["filePath"]; !ok {
		for _, key := range []string{"file_path", "Path", "path"} {
			if v, exists := out[key]; exists {
				out["filePath"] = v
				break
			}
		}
	}
	if _, ok := out["filePath"]; !ok && len(locations) > 0 && locations[0].Path != "" {
		out["filePath"] = locations[0].Path
	}
	if _, ok := out["command"]; !ok {
		if v, exists := out["CommandLine"]; exists {
			out["command"] = v
		}
	}
	if _, ok := out["description"]; !ok {
		if v, exists := out["toolSummary"]; exists {
			out["description"] = v
		}
	}
	return out
}

// decodeRaw decodes a free-form ACP value; an absent value is nil.
func decodeRaw(raw json.RawMessage) any {
	var v any
	_ = json.Unmarshal(raw, &v)
	return v
}

func decodeMaybeJSON(v any) any {
	s, ok := v.(string)
	if !ok {
		return v
	}
	trimmed := strings.TrimSpace(s)
	if len(trimmed) < 2 || (trimmed[0] != '{' && trimmed[0] != '[' && trimmed[0] != '"') {
		return v
	}
	var decoded any
	if err := json.Unmarshal([]byte(trimmed), &decoded); err == nil {
		return decoded
	}
	return v
}

// extractToolOutput prefers the content's text. Raw objects are shown only when
// the agent sent no content block: a block without text means no text output.
func extractToolOutput(contents []acp.ToolCallContent, rawOutput any) string {
	var parts []string
	hasBlock := false
	for _, item := range contents {
		switch {
		case item.Content != nil:
			hasBlock = true
			if t := contentBlockText(item.Content.Content); t != "" {
				parts = append(parts, t)
			}
		case item.Diff != nil:
			if item.Diff.Path != "" {
				parts = append(parts, item.Diff.Path)
			}
		}
	}
	if len(parts) > 0 {
		return strings.Join(parts, "\n")
	}
	switch v := rawOutput.(type) {
	case nil:
		return ""
	case string:
		return v
	case map[string]any, []any:
		if hasBlock {
			return ""
		}
	}
	if data, err := json.Marshal(rawOutput); err == nil {
		return string(data)
	}
	return ""
}

func contentBlockText(b acp.ContentBlock) string {
	if b.Text != nil {
		return b.Text.Text
	}
	return ""
}

func unwrapUserRequest(text string) string {
	if body, ok := strings.CutPrefix(text, "<USER_REQUEST>\n"); ok {
		if end := strings.LastIndex(body, "\n</USER_REQUEST>"); end >= 0 {
			return body[:end]
		}
	}
	return text
}

func derefString(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func parseACPTime(raw string) (int64, bool) {
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02 15:04:05Z07:00"} {
		if ts, err := time.Parse(layout, raw); err == nil {
			if ts.IsZero() {
				return 0, false
			}
			return ts.UnixMilli(), true
		}
	}
	return 0, false
}
