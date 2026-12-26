package autoapprove

import (
	"bytes"
	"encoding/json"
	"io"
	"maps"
	"sync"

	"github.com/ocman/ocman/internal/convevents"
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
	return &httpx.SSEFrameWriter{Dst: &replyAttributor{
		service: s, out: raw, late: late, slots: make(chan struct{}, maxHeldReplies),
	}}, late.close
}

type replyAttributor struct {
	service *Service
	out     io.Writer
	late    *Sink

	// slots bounds the held and queued events of this stream. A full stream
	// waits in Write, as it does for a subscriber that stopped reading.
	slots   chan struct{}
	mu      sync.Mutex
	queue   [][]byte
	sending bool
}

const maxHeldReplies = 64

func (a *replyAttributor) Write(block []byte) (int, error) {
	if !bytes.Contains(block, []byte(permissionRepliedEvent)) {
		return a.out.Write(block)
	}
	frame := v1map.ParseFrame(bytes.TrimRight(block, "\r\n"))
	event, ok := parseReplyEvent(frame)
	// A cancellation is nobody's answer: it resolves the prompt as it is.
	if !ok || event.Reason == convevents.ResolvedCancelled {
		return a.out.Write(block)
	}
	a.slots <- struct{}{}
	by, held := a.service.pluginReplyActor(event.SessionID, event.RequestID, event.Reply, func(by string) {
		a.deliver(event.attributed(by))
	})
	if held {
		return len(block), nil
	}
	<-a.slots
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

// deliver sends a held event in order. It never waits for the subscriber: the
// caller still has to record the reply.
func (a *replyAttributor) deliver(data []byte) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.queue = append(a.queue, data)
	if !a.sending {
		a.sending = true
		go a.send()
	}
}

func (a *replyAttributor) send() {
	for {
		a.mu.Lock()
		if len(a.queue) == 0 {
			a.sending = false
			a.mu.Unlock()
			return
		}
		data := a.queue[0]
		a.queue = a.queue[1:]
		a.mu.Unlock()
		a.late.write(permissionRepliedEvent, data)
		<-a.slots
	}
}

const permissionRepliedEvent = "permission.replied"

type replyEvent struct {
	SessionID string `json:"sessionID"`
	RequestID string `json:"requestID"`
	Reply     string `json:"reply"`
	Reason    string `json:"reason"`

	envelope, properties map[string]json.RawMessage
}

func parseReplyEvent(frame v1map.Frame) (event replyEvent, ok bool) {
	if json.Unmarshal(frame.Data, &event.envelope) != nil {
		return replyEvent{}, false
	}
	var typ string
	if raw, ok := event.envelope["type"]; ok && json.Unmarshal(raw, &typ) != nil {
		return replyEvent{}, false
	}
	if typ == "" {
		typ = frame.Event
	}
	properties, wrapped := event.envelope["properties"]
	if !wrapped {
		properties, event.envelope = frame.Data, map[string]json.RawMessage{}
	}
	if typ != permissionRepliedEvent || json.Unmarshal(properties, &event) != nil ||
		json.Unmarshal(properties, &event.properties) != nil {
		return replyEvent{}, false
	}
	return event, event.SessionID != "" && event.RequestID != ""
}

// attributed is the agent's event with by added to it.
func (e replyEvent) attributed(by string) []byte {
	properties, envelope := maps.Clone(e.properties), maps.Clone(e.envelope)
	properties["by"], _ = json.Marshal(by)
	envelope["type"], _ = json.Marshal(permissionRepliedEvent)
	envelope["properties"], _ = json.Marshal(properties)
	data, _ := json.Marshal(envelope)
	return data
}
