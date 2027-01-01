// Package providersupervisor hosts a provider independently of the dashboard.
//
// # Sequencing
//
// Every event gets a supervisor-wide sequence. Publish validates the event,
// sequences it, retains it on its session's spool for /events, folds it into
// session state and runs its apply callback, all in one critical section under
// Supervisor.mu. A sequence is therefore never visible before its apply ran,
// and streams see sequences in order without gaps. An event that fails
// validation is neither sequenced nor applied; Publish returns the error, and
// publishing the same event again returns it again. Never retry a publish.
//
// PublishIf, BeginTurn and headless prompt replays hold the same lock from
// their check to their last event: the condition observes every earlier apply,
// and a turn accepted after it was checked cannot be followed by its events.
//
// Spools live in memory only. They serve a dashboard that reconnects or
// restarts, which the supervisor outlives. They do not survive the supervisor:
// its children die with it, and the native history is authoritative then.
//
// # Retention
//
// A session's records are kept until its turn is acknowledged and every
// lease that may need them has passed it. Retention is per session: a
// snapshot lease holds back only its own session, while unscoped streams
// (the headless watcher) hold back every session. Past retainLimit records
// in a session, leases that hold its acknowledged turns are invalidated
// rather than pinning memory: an unclaimed snapshot lease then answers 409
// (refresh the snapshot) and an attached stream ends, so its consumer takes
// a new snapshot. Unacknowledged turns are never truncated.
package providersupervisor

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ocman/ocman/internal/providerprotocol"
)

// framingOverhead leaves room for an event's SSE framing.
const framingOverhead = 128

type record struct {
	Sequence  uint64
	Event     providerprotocol.Event
	Completed bool // a turn's idle edge, which a consumer may acknowledge
}

type sessionSpool struct {
	// records is strictly ascending by Sequence: commit appends the next
	// sequence and pruning only drops the head.
	records []record
	ack     uint64
	active  bool
	limited bool
	pending map[string]record
	// suggestion is the current suggested prompt; the next turn drops it.
	suggestion *providerprotocol.Event
}

// since returns the records after sequence. The result aliases records.
func (p *sessionSpool) since(sequence uint64) []record {
	start := sort.Search(len(p.records), func(i int) bool { return p.records[i].Sequence > sequence })
	return p.records[start:]
}

type cursorLease struct {
	cursor   uint64
	flushed  *atomic.Uint64 // highest sequence flushed to the wire; updated without Supervisor.mu
	inFlight *atomic.Uint64 // sequence currently being written/flushed; 0 when idle
	expires  time.Time      // zero means an attached stream
	session  string         // a snapshot's session; empty streams every session
}

func (l cursorLease) effectiveCursor() uint64 {
	if l.flushed != nil {
		if f := l.flushed.Load(); f > l.cursor {
			return f
		}
	}
	return l.cursor
}

// delivering reports whether the stream is currently flushing a frame that
// reaches at least target, so ACK-side pruning defers eviction until that
// flush finishes or fails.
func (l cursorLease) delivering(target uint64) bool {
	return l.inFlight != nil && l.inFlight.Load() >= target
}

// Supervisor serializes snapshot reads with publishing. Provider state must be
// updated only through Publish's apply callback, so snapshots cannot race deltas.
type Supervisor struct {
	notices        noticeFanout
	mu             sync.Mutex
	seq            uint64
	sessions       map[string]*sessionSpool
	leases         map[string]cursorLease
	evicted        map[string]bool // attached leases invalidated by the retention cap
	changed        chan struct{}
	draining       bool
	idleDrainToken string
	replacing      bool // the drain is a preserving one, for a newer build
	admitted       int
	backend        Backend
}

func New(backend Backend) *Supervisor {
	return &Supervisor{backend: backend, sessions: make(map[string]*sessionSpool), leases: make(map[string]cursorLease), evicted: make(map[string]bool), changed: make(chan struct{})}
}

// Active reports whether session id has an open turn or a pending prompt:
// what keeps /drain from reporting idle and its spool from truncating.
func (s *Supervisor) Active(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.sessions[id]
	return p != nil && (p.active || len(p.pending) != 0)
}

func (s *Supervisor) session(id string) *sessionSpool {
	p := s.sessions[id]
	if p == nil {
		p = &sessionSpool{pending: make(map[string]record)}
		s.sessions[id] = p
	}
	return p
}

// Publish sequences and exposes an event and updates provider state with apply.
// The callback must not call back into Supervisor.
func (s *Supervisor) Publish(event providerprotocol.Event, apply func()) error {
	return s.publishChosen(func() (providerprotocol.Event, func()) { return event, apply })
}

// publishChosen publishes the event choose returns. choose runs once every
// earlier event, such as a turn reset, has applied; it must not call back into
// Supervisor.
func (s *Supervisor) publishChosen(choose func() (providerprotocol.Event, func())) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	event, apply := choose()
	return s.commit(event, apply, false)
}

// PublishIf publishes events in order only while ok (if any) holds, atomically with
// BeginTurn: a turn accepted after ok was checked cannot be followed by these
// events (a stale idle edge). ok and apply must not call back into Supervisor.
func (s *Supervisor) PublishIf(ok func() bool, apply func(providerprotocol.Event), events ...providerprotocol.Event) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if ok != nil && !ok() {
		return false, nil
	}
	for _, event := range events {
		if err := s.commit(event, func() { apply(event) }, false); err != nil {
			return true, err
		}
	}
	return true, nil
}

// BeginTurn registers ownership before a backend schedules asynchronous work.
// Backends must call this before returning a successful turn-start response,
// never defer the first busy event to the child reader. A failed admission must
// not spawn a child. Publish session.idle when the registered turn finishes.
func (s *Supervisor) BeginTurn(id string, apply func()) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.draining {
		return fmt.Errorf("supervisor is draining")
	}
	props, _ := json.Marshal(map[string]any{"sessionID": id, "status": map[string]string{"type": "busy"}})
	return s.commit(providerprotocol.Event{Type: "session.status", Properties: props}, apply, false)
}

// eventMeta is what the supervisor reads from an event's properties.
type eventMeta struct {
	session, id, requestID, status string
}

func parseEvent(event providerprotocol.Event) (eventMeta, error) {
	var props struct {
		SessionID string `json:"sessionID"`
		ID        string `json:"id"`
		RequestID string `json:"requestID"`
		Info      struct {
			SessionID string `json:"sessionID"`
		} `json:"info"`
		Part struct {
			SessionID string `json:"sessionID"`
		} `json:"part"`
		Status json.RawMessage `json:"status"`
	}
	if err := json.Unmarshal(event.Properties, &props); err != nil {
		return eventMeta{}, err
	}
	meta := eventMeta{session: props.SessionID, id: props.ID, requestID: props.RequestID}
	if event.Type == "session.status" && len(props.Status) != 0 {
		var status struct {
			Type string `json:"type"`
		}
		if err := json.Unmarshal(props.Status, &status); err != nil {
			return eventMeta{}, err
		}
		meta.status = status.Type
	}
	if meta.session == "" {
		meta.session = props.Info.SessionID
	}
	if meta.session == "" {
		meta.session = props.Part.SessionID
	}
	if meta.session == "" {
		return eventMeta{}, fmt.Errorf("event missing sessionID")
	}
	if (event.Type == "permission.asked" || event.Type == "question.asked") && meta.id == "" {
		return eventMeta{}, fmt.Errorf("prompt missing id")
	}
	return meta, nil
}

var errOversized = errors.New("event exceeds size limit")

// checkSize bounds the encoding the stream sends as one SSE line, whose length
// consumers bound.
func checkSize(event providerprotocol.Event) error {
	data, err := json.Marshal(event)
	if err != nil {
		return err
	}
	if len(data) > providerprotocol.MaxEventBytes-framingOverhead {
		return errOversized
	}
	return nil
}

// commit validates event, assigns its sequence, exposes it and applies it.
// A replay re-delivers a pending prompt under a new sequence: it does not open
// a turn, so a prompt that outlived its turn's idle edge cannot hold the
// session active once it is resolved. Called with s.mu held.
func (s *Supervisor) commit(event providerprotocol.Event, apply func(), replay bool) error {
	if event.Type == "session.error" {
		event = stampTurnFailure(event)
	}
	meta, err := parseEvent(event)
	if err != nil {
		return err
	}
	if s.seq == ^uint64(0) {
		return fmt.Errorf("event sequence exhausted")
	}
	if err := checkSize(event); err != nil {
		return err
	}
	// Own the payload; callers often reuse a stream-json read buffer.
	event.Properties = append(json.RawMessage(nil), event.Properties...)
	p := s.session(meta.session)
	s.seq++
	rec := record{Sequence: s.seq, Event: event, Completed: event.Type == "session.idle" && !p.limited}
	p.records = append(p.records, rec)
	switch rec.Event.Type {
	case "permission.asked", "question.asked":
		p.pending[meta.id] = rec
		p.active = p.active || !replay
	case "permission.replied", "question.replied", "question.rejected":
		delete(p.pending, meta.requestID)
	case "session.status":
		p.limited = meta.status == "limited"
		switch meta.status {
		case "busy", "retry", "waiting", "limited":
			p.active = true
		}
		if meta.status == "busy" {
			p.suggestion = nil
		}
	case providerprotocol.EventPromptSuggestion:
		p.suggestion = &rec.Event
	case "session.idle":
		if !p.limited {
			p.active = false
		}
	}
	if apply != nil {
		apply()
	}
	close(s.changed)
	s.changed = make(chan struct{})
	return nil
}

func (s *Supervisor) newLease(cursor uint64, expires time.Time) (string, error) {
	return s.newScopedLease(cursor, expires, "")
}

func (s *Supervisor) newScopedLease(cursor uint64, expires time.Time, session string) (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	id := hex.EncodeToString(b[:])
	s.leases[id] = cursorLease{cursor: cursor, expires: expires, session: session}
	if !expires.IsZero() {
		time.AfterFunc(time.Until(expires), func() {
			s.mu.Lock()
			defer s.mu.Unlock()
			if lease, ok := s.leases[id]; ok && !lease.expires.IsZero() {
				delete(s.leases, id)
				s.prune()
			}
		})
	}
	return id, nil
}

func askedID(e providerprotocol.Event) string {
	if e.Type != "permission.asked" && e.Type != "question.asked" {
		return ""
	}
	var p struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(e.Properties, &p)
	return p.ID
}

func resolvedID(e providerprotocol.Event) string {
	if e.Type != "permission.replied" && e.Type != "question.replied" && e.Type != "question.rejected" {
		return ""
	}
	var p struct {
		RequestID string `json:"requestID"`
	}
	_ = json.Unmarshal(e.Properties, &p)
	return p.RequestID
}
