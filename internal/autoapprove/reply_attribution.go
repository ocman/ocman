package autoapprove

import (
	"bytes"
	"encoding/json"
	"io"

	"github.com/ocman/ocman/internal/convevents/v1map"
	"github.com/ocman/ocman/internal/httpx"
)

// AttributeReplies wraps a session stream's raw writer so that a permission
// reply says when a plugin gave it. The agent can publish that reply before
// ocman knows whether it accepted the plugin's request, and conversation
// clients keep only the first resolution they see, so such an event is held
// until the request settles and then sent through synthetic. This runs on the
// owner, so hubs receive the attributed event too. Call done when the stream
// ends; it stops later deliveries.
func (s *Service) AttributeReplies(raw, synthetic io.Writer, flush func()) (w io.Writer, done func()) {
	late := &Sink{w: synthetic, flush: flush}
	return &httpx.SSEFrameWriter{Dst: &replyAttributor{service: s, out: raw, late: late}}, late.close
}

type replyAttributor struct {
	service *Service
	out     io.Writer
	late    *Sink
}

func (a *replyAttributor) Write(block []byte) (int, error) {
	if !bytes.Contains(block, []byte(permissionRepliedEvent)) {
		return a.out.Write(block)
	}
	frame := v1map.ParseFrame(bytes.TrimRight(block, "\r\n"))
	event, ok := parseReplyEvent(frame)
	if !ok {
		return a.out.Write(block)
	}
	by, held := a.service.pluginReplyActor(event.SessionID, event.RequestID, event.Reply, func(by string) {
		a.late.write(permissionRepliedEvent, event.attributed(by))
	})
	if held {
		return len(block), nil
	}
	if by == "" {
		return a.out.Write(block)
	}
	var out bytes.Buffer
	if frame.ID != "" {
		out.WriteString("id: " + frame.ID + "\n")
	}
	WriteSSEEvent(&out, nil, permissionRepliedEvent, event.attributed(by))
	if _, err := a.out.Write(out.Bytes()); err != nil {
		return 0, err
	}
	return len(block), nil
}

const permissionRepliedEvent = "permission.replied"

type replyEvent struct {
	SessionID string `json:"sessionID"`
	RequestID string `json:"requestID"`
	Reply     string `json:"reply"`
	By        string `json:"by,omitempty"`
}

func parseReplyEvent(frame v1map.Frame) (replyEvent, bool) {
	var envelope struct {
		Type       string          `json:"type"`
		Properties json.RawMessage `json:"properties"`
	}
	if json.Unmarshal(frame.Data, &envelope) != nil {
		return replyEvent{}, false
	}
	typ, properties := envelope.Type, envelope.Properties
	if typ == "" {
		typ = frame.Event
	}
	if properties == nil {
		properties = frame.Data
	}
	var event replyEvent
	if typ != permissionRepliedEvent || json.Unmarshal(properties, &event) != nil {
		return replyEvent{}, false
	}
	return event, event.SessionID != "" && event.RequestID != ""
}

func (e replyEvent) attributed(by string) []byte {
	e.By = by
	data, _ := json.Marshal(map[string]any{"type": permissionRepliedEvent, "properties": e})
	return data
}
