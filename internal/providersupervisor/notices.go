package providersupervisor

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/ocman/ocman/internal/providerprotocol"
)

type noticeFanout struct {
	mu      sync.Mutex
	subs    map[chan []byte]string
	retries map[string][]byte
}

func (s *Supervisor) PublishNotice(n providerprotocol.SessionNotice) {
	s.publishLiveNotice(n, false)
}

// PublishSettlementRetry announces a stuck turn without adding to its spool.
func (s *Supervisor) PublishSettlementRetry(sessionID, message string) {
	s.publishLiveNotice(providerprotocol.SessionNotice{SessionID: sessionID, Severity: providerprotocol.SettlementRetrySeverity, Title: message}, true)
}

func (s *Supervisor) publishLiveNotice(n providerprotocol.SessionNotice, retry bool) {
	if n.SessionID == "" {
		return
	}
	props, _ := json.Marshal(n)
	data, _ := json.Marshal(providerprotocol.Event{Type: providerprotocol.EventSessionNotice, Properties: props})
	s.notices.mu.Lock()
	defer s.notices.mu.Unlock()
	if retry {
		if s.notices.retries == nil {
			s.notices.retries = make(map[string][]byte)
		}
		if s.notices.retries[n.SessionID] != nil {
			return
		}
		s.notices.retries[n.SessionID] = data
	}
	for ch, scope := range s.notices.subs {
		if scope == "" || scope == n.SessionID {
			select {
			case ch <- data:
			default:
			} // Slow readers can miss a notice, never a sequenced event.
		}
	}
}

func (s *Supervisor) ClearSettlementRetry(sessionID string) {
	f := &s.notices
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.retries, sessionID)
}

func (f *noticeFanout) current(data []byte) bool {
	var event providerprotocol.Event
	var notice providerprotocol.SessionNotice
	if json.Unmarshal(data, &event) != nil || json.Unmarshal(event.Properties, &notice) != nil || notice.Severity != providerprotocol.SettlementRetrySeverity {
		return true
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return bytes.Equal(f.retries[notice.SessionID], data)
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
	// Escalation may have followed the leased snapshot but preceded this
	// subscription. The stream rechecks current before writing the frame.
	if data := f.retries[scope]; data != nil {
		ch <- data
	}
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
