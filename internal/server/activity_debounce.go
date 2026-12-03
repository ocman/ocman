package server

import (
	"encoding/json"
	"sync"
	"time"
)

// sessionActivityEvent is the list-level activity heartbeat: it carries a
// session's newest timeUpdated so sidebar rows move without a refetch.
// OpenCode emits message and part events at token or flush granularity,
// orders of magnitude faster than any consumer renders them.
const sessionActivityEvent = "ocman.session.activity"

// activityDebounceWindow bounds one session's activity broadcasts to at
// most one per window. The payload is latest-wins (only timeUpdated) and
// the hub already delivers at most one payload per key to a subscriber, so
// publishing just the newest event in the window loses nothing. Status,
// idle and permission edges are separate events and never wait behind
// this window. A var so tests and benchmarks can retune it.
var activityDebounceWindow = time.Second

// deferredActivity holds the newest activity payload per session while a
// debounce window is open. One one-shot timer per session closes the
// window and publishes the stored payload through the full pipeline, so
// the producer pays a map store per token and the catalogue, version and
// fan-out work at most once per window.
type deferredActivity struct {
	mu       sync.Mutex
	latest   map[string][]byte // session key -> newest payload seen in the open window
	windowed map[string]bool   // keys whose window-closing timer is in flight
}

// deferSessionActivity stores an activity payload and reports whether the
// publish is deferred to the window close. The first event of a session in
// an idle period opens the window; later events only replace the stored
// payload. A payload without a session cannot be keyed per session, so it
// publishes inline like any other event.
func (s *Server) deferSessionActivity(data []byte) bool {
	var fields struct {
		SessionID string `json:"sessionID"`
		Platform  string `json:"platform"`
	}
	if json.Unmarshal(data, &fields) != nil || fields.SessionID == "" {
		return false
	}
	key := fields.Platform + "\x00" + fields.SessionID
	gate := &s.activityGate
	gate.mu.Lock()
	if gate.latest == nil {
		gate.latest = make(map[string][]byte)
		gate.windowed = make(map[string]bool)
	}
	gate.latest[key] = data
	if gate.windowed[key] {
		gate.mu.Unlock()
		return true
	}
	gate.windowed[key] = true
	gate.mu.Unlock()
	time.AfterFunc(activityDebounceWindow, func() { s.flushSessionActivity(key) })
	return true
}

// flushSessionActivity closes one session's window and publishes the newest
// stored payload, so the broadcast carries the final timeUpdated seen
// during the window, never a stale one. Events arriving while the flush
// runs open a fresh window. After the server stops, pending payloads are
// dropped rather than published into a closing lifetime.
func (s *Server) flushSessionActivity(key string) {
	gate := &s.activityGate
	gate.mu.Lock()
	data, pending := gate.latest[key]
	delete(gate.latest, key)
	delete(gate.windowed, key)
	gate.mu.Unlock()
	if !pending || s.lifetime().Err() != nil {
		return
	}
	s.publishGlobalEvent(sessionActivityEvent, data)
}
