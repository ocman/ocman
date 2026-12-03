package server

import (
	"encoding/json"
	"sync"
	"time"
)

const sessionActivityEvent = "ocman.session.activity"

// activityDebounceWindow is the trailing-edge window the activity debounce
// collapses token-granularity events into. Adapters raise one activity event
// per token, so without this each keystroke costs a session identity lookup,
// an event revision bump, a full fan-out and a snapshot invalidation. One
// broadcast per window per session still refreshes the sidebar and keeps the
// 5-second snapshot reconciliation as the floor.
const activityDebounceWindow = 300 * time.Millisecond

// activityTerminalTypes are activity payload types that must publish
// immediately: they end the running state. The production watcher today
// sends none of them (completion arrives as ocman.session.changed, which is
// never debounced), so this is the documented contract for producers that
// carry a type: holding a terminal marker for a window would show a
// finished session as running.
var activityTerminalTypes = map[string]bool{
	"session.idle":    true,
	"session.error":   true,
	"session.deleted": true,
}

// activityGate defers activity publications for one debounce window per
// session and keeps only the newest payload. Payloads are stored unmodified
// and published through publishGlobalEvent when the window closes, so the
// revision bump, identity resolution and field translation happen exactly
// once per window, as they do for every other event. Events arriving while
// a window is open replace its payload (latest wins); events arriving while
// the publication runs open a fresh window.
//
// The payload is JSON: broadcastGlobalEvent takes a []byte and the adapters'
// activity payloads carry sessionID and a timeUpdated field; a payload that
// cannot be attributed to a session is published undebounced rather than
// dropped.
type activityGate struct {
	// mu orders the window map against the timer callbacks, the window
	// close, and stop. The publication itself never runs under it.
	mu sync.Mutex
	// latest holds the newest unpublished payload per session key.
	latest map[string][]byte
	// timers holds the open windows, keyed like latest.
	timers map[string]*time.Timer
	// stopped is set once by stopSessionActivity; no window opens after.
	stopped bool
	// flushes tracks publications in flight so shutdown can join them
	// before finalizers close the databases they read.
	flushes sync.WaitGroup
	// publish runs one deferred publication. Tests replace it to hold a
	// publication open and observe stop's join.
	publish func(event string, data []byte)
}

// deferSessionActivity stores an activity event for deferred publication,
// returning false when the caller must publish it immediately instead.
func (s *Server) deferSessionActivity(data []byte) bool {
	var p struct {
		SessionID string `json:"sessionID"`
		Platform  string `json:"platform"`
		Type      string `json:"type"`
	}
	if err := json.Unmarshal(data, &p); err != nil || p.SessionID == "" {
		return false
	}
	if activityTerminalTypes[p.Type] {
		return false
	}
	key := p.Platform + "\x00" + p.SessionID

	gate := &s.activityGate
	gate.mu.Lock()
	if gate.stopped {
		gate.mu.Unlock()
		return false
	}
	if gate.latest == nil {
		gate.latest = make(map[string][]byte)
		gate.timers = make(map[string]*time.Timer)
	}
	gate.latest[key] = data
	if _, open := gate.timers[key]; open {
		gate.mu.Unlock()
		return true
	}
	// Scheduled under the mutex: the callback acts through the same mutex,
	// so the window and its timer are stored before it can run.
	gate.timers[key] = time.AfterFunc(activityDebounceWindow, func() { s.flushSessionActivity(key) })
	gate.mu.Unlock()
	return true
}

// flushSessionActivity closes one session's window and publishes the newest
// stored payload through the full pipeline. Events arriving while the
// publication runs open a fresh window. The publication is joined by
// stopSessionActivity before teardown closes the databases it reads.
func (s *Server) flushSessionActivity(key string) {
	gate := &s.activityGate
	gate.mu.Lock()
	delete(gate.timers, key)
	data, pending := gate.latest[key]
	delete(gate.latest, key)
	if gate.stopped {
		gate.mu.Unlock()
		return
	}
	gate.flushes.Add(1)
	publish := gate.publish
	if publish == nil {
		publish = s.publishGlobalEvent
	}
	gate.mu.Unlock()
	defer gate.flushes.Done()
	if pending {
		publish(sessionActivityEvent, data)
	}
}

// stopSessionActivity ends the activity debounce: it admits no further
// windows, stops every pending timer and drops its payload, and joins a
// publication whose callback had already started. Call it while the server
// context is canceled but before finalizers close state.db.
func (s *Server) stopSessionActivity() {
	gate := &s.activityGate
	gate.mu.Lock()
	gate.stopped = true
	for key, timer := range gate.timers {
		timer.Stop()
		delete(gate.timers, key)
	}
	gate.latest = nil
	gate.mu.Unlock()
	gate.flushes.Wait()
}

// closeAllActivityWindows publishes every pending window now and waits for
// the publications. Benchmarks use it to close each iteration's window
// without permanently stopping the gate.
func (s *Server) closeAllActivityWindows() {
	gate := &s.activityGate
	gate.mu.Lock()
	publish := gate.publish
	if publish == nil {
		publish = s.publishGlobalEvent
	}
	for key, timer := range gate.timers {
		timer.Stop()
		delete(gate.timers, key)
		data, pending := gate.latest[key]
		delete(gate.latest, key)
		if !pending {
			continue
		}
		gate.flushes.Add(1)
		go func() {
			defer gate.flushes.Done()
			publish(sessionActivityEvent, data)
		}()
	}
	gate.mu.Unlock()
	gate.flushes.Wait()
}
