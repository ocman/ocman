package providersupervisor

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/ocman/ocman/internal/providerprotocol"
)

type noticeFanout struct {
	mu   sync.Mutex
	subs map[chan []byte]string
}

func (s *Supervisor) PublishNotice(n providerprotocol.SessionNotice) {
	if n.SessionID == "" {
		return
	}
	props, _ := json.Marshal(n)
	data, _ := json.Marshal(providerprotocol.Event{Type: providerprotocol.EventSessionNotice, Properties: props})
	s.notices.mu.Lock()
	defer s.notices.mu.Unlock()
	for ch, scope := range s.notices.subs {
		if scope == "" || scope == n.SessionID {
			select {
			case ch <- data:
			default:
			} // Slow readers can miss a notice, never a sequenced event.
		}
	}
}

func (f *noticeFanout) subscribe(scope string, enabled bool) (<-chan []byte, func()) {
	if !enabled {
		return nil, func() {}
	}
	ch := make(chan []byte, 8)
	f.mu.Lock()
	if f.subs == nil {
		f.subs = make(map[chan []byte]string)
	}
	f.subs[ch] = scope
	f.mu.Unlock()
	return ch, func() {
		f.mu.Lock()
		delete(f.subs, ch)
		f.mu.Unlock()
	}
}

func writeNotice(w http.ResponseWriter, ctrl *http.ResponseController, flusher http.Flusher, data []byte) error {
	_ = ctrl.SetWriteDeadline(time.Now().Add(30 * time.Second))
	if _, err := fmt.Fprintf(w, "data: %s\n\n", data); err != nil {
		return err
	}
	flusher.Flush()
	return nil
}
