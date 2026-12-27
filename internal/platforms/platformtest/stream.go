package platformtest

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"sync"

	"github.com/ocman/ocman/internal/providerprotocol"
)

// PartText folds provider events the way a conversation reader does: an upsert
// replaces a part's text and a delta extends it. A delta without its part is an
// error, since a reader could not show it.
func PartText(events []providerprotocol.Event) (map[string]string, error) {
	text := map[string]string{}
	for _, e := range events {
		var p struct {
			Part struct {
				ID   string `json:"id"`
				Text string `json:"text"`
			} `json:"part"`
			PartID string `json:"partID"`
			Delta  string `json:"delta"`
		}
		if err := json.Unmarshal(e.Properties, &p); err != nil {
			return nil, err
		}
		switch e.Type {
		case "message.part.updated":
			text[p.Part.ID] = p.Part.Text
		case "message.part.delta":
			if _, ok := text[p.PartID]; !ok {
				return nil, fmt.Errorf("delta for unknown part %s", p.PartID)
			}
			text[p.PartID] += p.Delta
		}
	}
	return text, nil
}

// EventRecorder collects events from a handler or an SSE stream.
type EventRecorder struct {
	mu     sync.Mutex
	events []providerprotocol.Event
	raw    bytes.Buffer
}

// Add records one event, as an adapter's event handler.
func (r *EventRecorder) Add(e providerprotocol.Event) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, e)
}

// Write records the events of an SSE stream, as a ProxyEvents writer.
func (r *EventRecorder) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.raw.Write(p)
	for {
		frame, rest, ok := bytes.Cut(r.raw.Bytes(), []byte("\n\n"))
		if !ok {
			return len(p), nil
		}
		for line := range strings.Lines(string(frame)) {
			data, ok := strings.CutPrefix(strings.TrimSuffix(line, "\n"), "data: ")
			if !ok {
				continue
			}
			var e providerprotocol.Event
			if err := json.Unmarshal([]byte(data), &e); err != nil {
				return 0, err
			}
			r.events = append(r.events, e)
		}
		r.raw.Next(r.raw.Len() - len(rest))
	}
}

// Events returns the events recorded so far.
func (r *EventRecorder) Events() []providerprotocol.Event {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]providerprotocol.Event(nil), r.events...)
}
