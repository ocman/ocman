package providersupervisor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/ocman/ocman/internal/providerprotocol"
)

// Backend supplies provider-specific operations and current state as v1
// upserts. Snapshot is called under the publishing lock and must not publish.
// Turn-start handlers must synchronously call BeginTurn before scheduling child
// work or returning success. Handler return alone cannot establish turn state.
type Backend struct {
	Hello    providerprotocol.Hello
	Handler  http.Handler
	Snapshot func(context.Context, string) ([]providerprotocol.Event, error)
	// Held reports work outside a turn, such as schedules, that stopping the
	// process would lose. Nil when the backend has none.
	Held func() bool
}

func wireError(w http.ResponseWriter, status int, err error) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(providerprotocol.Error{Message: err.Error()})
}

func (s *Supervisor) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/hello":
		hello := s.backend.Hello
		s.mu.Lock()
		hello.IdleDrainToken = s.idleDrainToken
		s.mu.Unlock()
		hello.ReplacementDrain = true
		hello.Capabilities.Replay = true
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(hello)
	case r.Method == http.MethodGet && r.URL.Path == "/events":
		s.events(w, r)
	case r.Method == http.MethodPost && (r.URL.Path == "/drain" || r.URL.Path == "/drain-idle"):
		token := r.URL.Query().Get("token")
		if r.URL.Path == "/drain-idle" && (token == "" || len(token) > 128) {
			wireError(w, 400, fmt.Errorf("idle drain token is required and must be at most 128 bytes"))
			return
		}
		// preserve asks for an idle state in which stopping loses nothing.
		preserve := r.URL.Path == "/drain-idle" && r.URL.Query().Get("preserve") != ""
		// Backends publish under s.mu, so ask about held work without it. Only
		// a turn adds such work and every turn publishes, so an unchanged
		// sequence means the answer still holds. Nothing pauses meanwhile.
		var asked uint64
		var held bool
		if preserve && s.backend.Held != nil {
			s.mu.Lock()
			asked = s.seq
			s.mu.Unlock()
			held = s.backend.Held()
		}
		s.mu.Lock()
		idle := s.admitted == 0
		if preserve && (held || s.unackedLocked() || s.backend.Held != nil && s.seq != asked) {
			idle = false
		}
		for _, p := range s.sessions {
			if p.active || len(p.pending) != 0 {
				idle = false
			}
		}
		if r.URL.Path == "/drain" {
			s.draining, s.replacing = true, false
			s.idleDrainToken = "" // Replacement supersedes any cleanup pause.
		} else if s.draining {
			idle = idle && s.idleDrainToken == token
		} else if idle {
			s.draining, s.idleDrainToken, s.replacing = true, token, preserve
		}
		s.mu.Unlock()
		_ = json.NewEncoder(w).Encode(providerprotocol.DrainState{Idle: idle})
	case r.Method == http.MethodPost && r.URL.Path == "/resume":
		s.mu.Lock()
		if token := r.URL.Query().Get("token"); token != "" && token == s.idleDrainToken {
			s.draining, s.idleDrainToken, s.replacing = false, "", false
		}
		s.mu.Unlock()
		_ = json.NewEncoder(w).Encode(providerprotocol.DrainState{})
	case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/snapshot"):
		s.snapshot(w, r)
	case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/ack"):
		s.ack(w, r)
	default:
		s.mu.Lock()
		draining, replacing := s.draining, s.replacing
		// Stopping native work, like abort, ends work rather than starting it.
		startsTurn := r.Method != http.MethodGet && !strings.HasPrefix(r.URL.Path, "/permissions/") && !strings.HasPrefix(r.URL.Path, "/questions/") && !strings.HasSuffix(r.URL.Path, "/abort") && !strings.HasSuffix(r.URL.Path, "/native-work")
		if startsTurn && !draining {
			s.admitted++
		}
		s.mu.Unlock()
		// Replies and abort remain usable while draining; no new turn can start.
		if draining && startsTurn {
			refusal := providerprotocol.Error{Message: "supervisor is draining"}
			if replacing {
				refusal.Code = providerprotocol.CodeSupervisorReplaced
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusConflict)
			_ = json.NewEncoder(w).Encode(refusal)
			return
		}
		if startsTurn {
			defer func() { s.mu.Lock(); s.admitted--; s.mu.Unlock() }()
		}
		if s.backend.Handler == nil {
			wireError(w, 501, fmt.Errorf("provider operation unavailable"))
			return
		}
		s.backend.Handler.ServeHTTP(w, r)
	}
}

// unackedLocked reports a finished turn the dashboard has not recorded yet.
func (s *Supervisor) unackedLocked() bool {
	for _, p := range s.sessions {
		for _, rec := range p.records {
			if rec.Completed && rec.Sequence > p.ack {
				return true
			}
		}
	}
	return false
}

func sessionRoute(path, suffix string) string {
	if !strings.HasPrefix(path, "/sessions/") || !strings.HasSuffix(path, suffix) {
		return ""
	}
	id := strings.TrimSuffix(strings.TrimPrefix(path, "/sessions/"), suffix)
	if strings.Contains(id, "/") {
		return ""
	}
	return id
}

func (s *Supervisor) snapshot(w http.ResponseWriter, r *http.Request) {
	id := sessionRoute(r.URL.Path, "/snapshot")
	if id == "" {
		wireError(w, 400, fmt.Errorf("invalid session"))
		return
	}
	s.mu.Lock()
	if s.backend.Snapshot == nil {
		s.mu.Unlock()
		wireError(w, 501, fmt.Errorf("snapshot unavailable"))
		return
	}
	events, err := s.backend.Snapshot(r.Context(), id)
	if err != nil {
		s.mu.Unlock()
		wireError(w, 500, err)
		return
	}
	// Pending prompts are state, and are present even when before the cursor.
	owned := make([]providerprotocol.Event, 0, len(events)+len(s.session(id).pending))
	for _, event := range events {
		event.Properties = append(json.RawMessage(nil), event.Properties...)
		owned = append(owned, event)
	}
	for _, rec := range s.session(id).pending {
		event := rec.Event
		event.Properties = append(json.RawMessage(nil), event.Properties...)
		owned = append(owned, event)
	}
	if suggestion := s.session(id).suggestion; suggestion != nil {
		owned = append(owned, *suggestion)
	}
	cursor := s.seq
	lease, err := s.newScopedLease(cursor, time.Now().Add(time.Minute), id)
	s.mu.Unlock()
	if err != nil {
		wireError(w, 500, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(providerprotocol.Snapshot{Cursor: cursor, Lease: lease, Events: owned})
}

func (s *Supervisor) ack(w http.ResponseWriter, r *http.Request) {
	id := sessionRoute(r.URL.Path, "/ack")
	var ack providerprotocol.TurnAck
	if id == "" || json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024)).Decode(&ack) != nil {
		wireError(w, 400, fmt.Errorf("invalid acknowledgment"))
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.session(id)
	valid := ack.Sequence != 0 && ack.Sequence == p.ack
	for _, rec := range p.records {
		if rec.Sequence == ack.Sequence && rec.Completed {
			valid = true
		}
	}
	if !valid {
		wireError(w, 409, fmt.Errorf("acknowledgment is not a completed turn"))
		return
	}
	if ack.Sequence > p.ack {
		p.ack = ack.Sequence
	}
	s.prune()
	w.WriteHeader(http.StatusNoContent)
}

var errLeaseEvicted = errors.New("lease fell behind the retention cap")

func (s *Supervisor) events(w http.ResponseWriter, r *http.Request) {
	after := uint64(0)
	var err error
	if value := r.URL.Query().Get("after"); value != "" {
		after, err = strconv.ParseUint(value, 10, 64)
	}
	if err != nil {
		wireError(w, 400, fmt.Errorf("invalid cursor"))
		return
	}
	s.mu.Lock()
	lease := r.URL.Query().Get("lease")
	scope := "" // a snapshot's session, or every session
	flushed := &atomic.Uint64{}
	flushed.Store(after)
	inFlight := &atomic.Uint64{}
	if lease != "" {
		pin, ok := s.leases[lease]
		if !ok || pin.cursor != after || pin.expires.IsZero() || time.Now().After(pin.expires) {
			s.mu.Unlock()
			wireError(w, 409, fmt.Errorf("snapshot lease expired; refresh snapshot"))
			return
		}
		scope = pin.session
		s.leases[lease] = cursorLease{cursor: after, flushed: flushed, inFlight: inFlight, session: scope}
	} else {
		if after > s.seq {
			s.mu.Unlock()
			wireError(w, 409, fmt.Errorf("cursor ahead of supervisor"))
			return
		}
		lease, err = s.newLease(after, time.Time{})
		if err != nil {
			s.mu.Unlock()
			wireError(w, 500, err)
			return
		}
		s.leases[lease] = cursorLease{cursor: after, flushed: flushed, inFlight: inFlight, session: scope}
	}
	// Headless reconnects must see unresolved requests even when after their
	// original event. New sequences preserve strict exclusive-cursor semantics.
	headless := r.URL.Query().Get("consumer") == "headless"
	notices, unsubscribe := s.notices.subscribe(scope, !headless && r.URL.Query().Get(providerprotocol.LiveNoticesQuery) == "1")
	defer unsubscribe()
	if headless {
		var pending []providerprotocol.Event
		for _, p := range s.sessions {
			for _, rec := range p.pending {
				if rec.Sequence <= after {
					pending = append(pending, rec.Event)
				}
			}
		}
		for _, event := range pending {
			if err = s.commit(event, nil, true); err != nil {
				break
			}
		}
	}
	s.mu.Unlock()
	defer func() {
		inFlight.Store(0)
		s.mu.Lock()
		delete(s.leases, lease)
		delete(s.evicted, lease)
		s.prune()
		s.mu.Unlock()
	}()
	if err != nil {
		wireError(w, 500, err)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	flusher, ok := w.(http.Flusher)
	if !ok {
		wireError(w, 500, fmt.Errorf("streaming unsupported"))
		return
	}
	_, _ = fmt.Fprint(w, ": connected\n\n")
	flusher.Flush()
	heartbeat := time.NewTicker(15 * time.Second)
	defer heartbeat.Stop()
	controller := http.NewResponseController(w)
	// advanceLease records frame progress and checks eviction without pruning
	// every session on each replay frame.
	advanceLease := func(cursor uint64) error {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.evicted[lease] {
			return errLeaseEvicted
		}
		s.leases[lease] = cursorLease{cursor: cursor, flushed: flushed, inFlight: inFlight, session: scope}
		return nil
	}
	// pruneAfterBatch coalesces full spool pruning to batch boundaries.
	pruneAfterBatch := func() error {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.evicted[lease] {
			return errLeaseEvicted
		}
		s.prune()
		return nil
	}
	var pendingNotice []byte
	for {
		s.mu.Lock()
		if s.evicted[lease] {
			s.mu.Unlock()
			return
		}
		var batch []record
		mark := s.seq
		if p := s.sessions[scope]; scope != "" && p != nil {
			batch = append(batch, p.since(after)...)
		} else if scope == "" {
			for _, p := range s.sessions {
				for _, rec := range p.since(after) {
					if headless && rec.Sequence <= p.ack && strings.HasPrefix(rec.Event.Type, "session.") {
						rec.Event.Acknowledged = true // history kept for a late resolution
					}
					batch = append(batch, rec)
				}
			}
		}
		notify := s.changed
		s.mu.Unlock()
		sort.Slice(batch, func(i, j int) bool { return batch[i].Sequence < batch[j].Sequence })
		if len(batch) > 0 {
			for _, rec := range batch {
				if rec.Event.Type == providerprotocol.EventSessionNotice {
					after = rec.Sequence
					continue
				}
				data, encodeErr := json.Marshal(rec.Event)
				if encodeErr != nil {
					return
				}
				// A slow browser cannot hold a spool forever or prevent draining.
				inFlight.Store(rec.Sequence)
				_ = controller.SetWriteDeadline(time.Now().Add(30 * time.Second))
				if _, err := fmt.Fprintf(w, "id: %d\ndata: %s\n\n", rec.Sequence, data); err != nil {
					return
				}
				flusher.Flush()
				after = rec.Sequence
				flushed.Store(after)
				inFlight.Store(0)
				if advanceLease(after) != nil {
					return
				}
			}
			if pruneAfterBatch() != nil {
				return
			}
		}
		// A scoped stream has seen every record of its session up to mark, so it
		// does not pin other sessions' records below it.
		if scope != "" && mark > after {
			after = mark
			flushed.Store(after)
			if advanceLease(after) != nil || pruneAfterBatch() != nil {
				return
			}
		}
		// Replay status committed before the notice even when both channels
		// became ready while the previous batch was flushing.
		if pendingNotice != nil && writeNotice(w, controller, flusher, pendingNotice) != nil {
			return
		}
		pendingNotice = nil
		select {
		case <-r.Context().Done():
			return
		case <-notify:
		case pendingNotice = <-notices:
		case <-heartbeat.C:
			_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(30 * time.Second))
			if _, err := fmt.Fprint(w, ": heartbeat\n\n"); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}

// Serve owns only a private unix socket. A dashboard restart does not cancel
// this process's context or its provider children.
func (s *Supervisor) Serve(ctx context.Context, socket string) error {
	listener, err := net.Listen("unix", socket)
	if err != nil {
		return err
	}
	defer listener.Close()
	defer os.Remove(socket)
	if err := os.Chmod(socket, 0600); err != nil {
		return err
	}
	server := &http.Server{Handler: s, ReadHeaderTimeout: 5 * time.Second}
	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-ctx.Done():
			_ = server.Close()
		case <-done:
		}
	}()
	err = server.Serve(listener)
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}
