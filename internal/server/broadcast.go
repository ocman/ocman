package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"

	log "github.com/sirupsen/logrus"

	"github.com/ocman/ocman/internal/asides"
	"github.com/ocman/ocman/internal/httpx"
)

// --- Global broadcast hub ---
//
// The per-session SSE registry (sseSessions) only reaches the single
// connection that's currently viewing a session. Some events need to
// reach *every* connected client regardless of which page they're on —
// notably "this permission was resolved" so cross-page prompt toasts
// can clear the moment the LLM judge auto-approves, instead of waiting
// for the next /api/sessions/notify poll.
//
// broadcastHub is a tiny fan-out: clients subscribe by registering a
// buffered channel; broadcast() pushes a serialized event to every
// subscriber. Slow/blocked subscribers are skipped (non-blocking send)
// so one stuck client can't stall the auto-approve goroutine.

// broadcastEvent is a single named event delivered to every global
// subscriber. Mirrors the SSE wire shape (event name + JSON data).
type broadcastEvent struct {
	event string
	data  []byte
	key   string // coalesceKey, computed once per broadcast
	// change is the decoded ocman.session.changed payload (decoded once per
	// broadcast and shared read-only), so merging parked changes under the
	// subscriber lock is map work only. A merge clears data; batch
	// re-encodes it after the lock is released.
	change *sessionChange
}

// coalescingEvents are last-write-wins per coalesceKey: a newer payload
// fully supersedes an older one for the same key, so they must never be
// dropped on a full buffer (unlike edge/notification events, where the
// notify poll is an acceptable backstop). When the buffer is full, the
// hub stores the latest payload per key on the subscriber and the SSE
// writer flushes it — guaranteeing the freshest state reaches the client
// without ever blocking a producer. The key is derived by coalesceKey
// (event + session id).
//
// Session events are identity-keyed: the
// consumer re-reads state on receipt (useGlobalEvents refetches; the
// provisional session/patch payloads are optimizations ahead of that
// refetch), so keeping only the newest per (event, session) is safe —
// and dropping them stalled queue drain, notifications, and the sidebar
// under bursts (#490).
var coalescingEvents = map[string]bool{
	"ocman.queue.updated":    true,
	"ocman.session.idle":     true,
	"ocman.session.seen":     true,
	"ocman.session.changed":  true,
	"ocman.session.activity": true,
	"ocman.projects.changed": true,
	"ocman.inbox.changed":    true,
	sessionModelsEvent:       true,
	asides.Event:             true,
}

// broadcastSub is one connected /api/events client. Non-coalescing events
// go through the bounded, lossy channel (ch). Coalescing events that don't
// fit are parked in pending (latest-wins per key) and the writer is woken
// via wake.
type broadcastSub struct {
	ch   chan broadcastEvent
	wake chan struct{} // buffered(1) signal: pending has entries to flush

	mu      sync.Mutex
	pending map[string]broadcastEvent // key -> latest coalesced event
	closed  bool

	wait bool // an MCP session wait; set before registration
}

// broadcastHub fans out events to all connected /api/events clients.
type broadcastHub struct {
	// publishMu serializes whole publications, so every subscriber sees
	// events in the same order (full-state snapshots are applied as-is).
	// mu guards only membership.
	publishMu sync.Mutex
	snapshot  []*broadcastSub // reused only while publishMu is held
	mu        sync.Mutex
	subs      map[*broadcastSub]struct{}
	waits     int // members of subs that are MCP session waits
}

func newBroadcastHub() *broadcastHub {
	return &broadcastHub{subs: make(map[*broadcastSub]struct{})}
}

// coalesceKey identifies a last-write-wins stream for an event: same event
// + same session collapses to one pending entry. Falls back to the event
// name when no session id is present.
func coalesceKey(event string, data []byte) string {
	if event == sessionModelsEvent {
		// The payload is the identity: a session's list or a directory's.
		return event + "\x00" + string(data)
	}
	var p struct {
		SessionID string `json:"sessionID"`
		Platform  string `json:"platform"`
		RunID     string `json:"runId"`
	}
	if err := json.Unmarshal(data, &p); err == nil && p.SessionID != "" {
		if p.Platform != "" {
			return event + "\x00" + p.Platform + "\x00" + p.SessionID
		}
		return event + "\x00" + p.SessionID
	}
	if p.RunID != "" {
		return event + "\x00" + p.RunID
	}
	return event
}

// broadcast delivers event to every current subscriber. Never blocks a
// producer. Non-coalescing events are dropped on a full buffer (the
// notify poll is the backstop); coalescing events are instead parked as
// the latest-wins pending state for the subscriber and the writer is
// woken to flush them, so the freshest full-state snapshot is never lost.
//
// The event is parsed once, before taking any lock. The membership lock
// covers only the snapshot: deliver tolerates a subscriber that
// unsubscribes meanwhile, and subscribing never waits on a fan-out.
func (h *broadcastHub) broadcast(event string, data []byte) {
	ev := broadcastEvent{event: event, data: data}
	if coalescingEvents[event] {
		ev.key = coalesceKey(event, data)
		if event == "ocman.session.changed" {
			ev.change = decodeSessionChange(data)
		}
	}
	h.publishMu.Lock()
	defer h.publishMu.Unlock()
	h.mu.Lock()
	subs := h.snapshot[:0]
	for sub := range h.subs {
		subs = append(subs, sub)
	}
	h.mu.Unlock()
	var merges sessionChangeMerger
	for _, sub := range subs {
		sub.deliverMerged(ev, &merges)
	}
	clear(subs) // do not retain disconnected subscribers between publications
	h.snapshot = subs[:0]
}

// deliverMerged queues ev on the subscriber's buffer, or parks it when it is a
// coalescing event that doesn't fit. Once a key is parked, later events
// for it are parked too until the writer takes them: sending one through
// the buffer could overtake the older parked payload. The whole decision
// runs under s.mu, and the writer takes buffer and parked events as one
// batch under the same lock (takeBatch), so each key's events reach the
// client in publish order. ev.key must already be set for coalescing events.
func (s *broadcastSub) deliverMerged(ev broadcastEvent, merges *sessionChangeMerger) {
	coalescing := coalescingEvents[ev.event]
	key := ev.key
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	if _, parked := s.pending[key]; !coalescing || !parked {
		select {
		case s.ch <- ev:
			s.mu.Unlock()
			return
		default:
		}
	}
	if !coalescing {
		s.mu.Unlock()
		// Non-coalescing edge event — drop (notify poll backstop).
		// Logged so a systematic backlog is visible instead of
		// presenting as unexplained lag (#490).
		log.WithField("event", ev.event).Debug("global SSE: dropped event for slow subscriber")
		return
	}
	if old, ok := s.pending[key]; ok && ev.event == "ocman.session.changed" {
		ev = merges.merge(old, ev)
	}
	s.pending[key] = ev
	s.mu.Unlock()
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// takeBatch atomically removes everything buffered, then everything
// parked, in that order. Buffered events for a key are always older than
// its parked one, and no producer can interleave while the batch is taken.
// The caller writes the batch outside the lock.
func (s *broadcastSub) takeBatch() []broadcastEvent {
	s.mu.Lock()
	var batch []broadcastEvent
	for n := len(s.ch); n > 0; n-- {
		batch = append(batch, <-s.ch)
	}
	for k, ev := range s.pending {
		batch = append(batch, ev)
		delete(s.pending, k)
	}
	s.mu.Unlock()
	return encodeAll(batch)
}

// broadcastGlobalEvent is the Server-level helper used by other code
// paths to push an event to every connected /api/events client. No-op
// if the hub hasn't been initialised (e.g. zero-value Server in tests).
// Token-level activity heartbeats are coalesced per session first; every
// other event publishes through the full pipeline immediately.
func (s *Server) broadcastGlobalEvent(event string, data []byte) {
	if s == nil {
		return
	}
	if event == sessionActivityEvent && s.deferSessionActivity(data) {
		return
	}
	s.publishGlobalEvent(event, data)
}

// publishGlobalEvent runs one publication end to end: snapshot fence,
// ordering revision, public identity, fan-out and the history hint. It is
// synchronous; the activity debounce calls it once per window instead of
// once per token. Only pure sidebar-streaming events delay their fence;
// every other invalidating event can trigger an immediate client recheck
// (useGlobalEvents surfaces prompts and clears toasts with a notify
// recheck), whose answer must already reflect the event.
func (s *Server) publishGlobalEvent(event string, data []byte) {
	if invalidatesSessionSnapshots(event) {
		if event == "ocman.session.changed" {
			s.sessionSnapshots.invalidateSoon()
		} else {
			s.sessionSnapshots.invalidate()
		}
	}
	if s.broadcastHub == nil {
		return
	}
	data = s.versionSessionEvent(event, data)
	if public, ok := s.publicSessionEvent(event, data); ok {
		s.broadcastHub.broadcast(event, public)
	}
	s.observeHistoryChange(event, data)
}

// broadcastPermissionResolved resolves the permission's Inbox item, then
// broadcasts that the prompt is no longer pending (auto-approved, or
// answered via the TUI / another tab). reason is a short tag for
// diagnostics ("auto-approved", "replied").
func (s *Server) broadcastPermissionResolved(platform, sessionID, permissionID, reason string) {
	s.resolvePermissionInbox(s.lifetime(), platform, sessionID, permissionID)
	s.broadcastResolved("ocman.permission.resolved", "permissionId", platform, sessionID, permissionID, reason)
}

// broadcastResolved broadcasts that a prompt is no longer pending, so
// cross-page prompt toasts for the session clear immediately. idKey names
// the prompt ID field: "permissionId" or "requestId" for questions.
func (s *Server) broadcastResolved(event, idKey, platform, sessionID, id, reason string) {
	if sessionID == "" {
		return
	}
	payload, _ := json.Marshal(map[string]string{ // A string map cannot fail to marshal.
		"platform":  platform,
		"sessionID": sessionID,
		idKey:       id,
		"reason":    reason,
	})
	s.broadcastGlobalEvent(event, payload)
}

// sseKeepaliveInterval is how often browser streams carry a named
// keepalive: it keeps idle proxies open and lets the client detect a
// half-open stream (frontend KEEPALIVE_TIMEOUT_MS). A var for tests.
var sseKeepaliveInterval = 15 * time.Second

// sseWriteTimeout bounds each write to a browser stream, so a client that
// stopped reading is dropped (and unsubscribed) instead of pinning its
// goroutine until TCP gives up. A var for tests.
var sseWriteTimeout = 30 * time.Second

// writeSSE writes one chunk under a fresh write deadline and flushes it.
// Writers without deadline support (test recorders) write without one.
func writeSSE(w http.ResponseWriter, rc *http.ResponseController, chunk []byte) error {
	if err := rc.SetWriteDeadline(time.Now().Add(sseWriteTimeout)); err != nil && !errors.Is(err, http.ErrNotSupported) {
		return err
	}
	if _, err := w.Write(chunk); err != nil {
		return err
	}
	return rc.Flush()
}

func sseEventChunk(ev broadcastEvent) []byte {
	return fmt.Appendf(nil, "event: %s\ndata: %s\n\n", ev.event, ev.data)
}

// handleGlobalEvents serves GET /api/events: an app-wide SSE stream
// that fans out broadcast events to every connected client regardless
// of which page they're on. Used by the frontend to clear cross-page
// prompt toasts the moment a permission is resolved (e.g. auto-approved
// by the LLM judge) instead of waiting for the next notify poll.
func (s *Server) handleGlobalEvents(w http.ResponseWriter, r *http.Request) {
	if s.broadcastHub == nil {
		http.Error(w, "broadcast hub unavailable", http.StatusServiceUnavailable)
		return
	}

	if _, ok := w.(http.Flusher); !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}

	// Admission before any streaming starts: past the hub's cap new
	// clients get 503 instead of joining, so a reconnect storm cannot
	// grow membership — and every live subscriber keeps its stream.
	// 503 is the deliberate choice: fatal to the native EventSource
	// (readyState CLOSED, the browser does not retry), yet retryable at
	// the app level — the frontend's onerror handler reconnects on its
	// own exponential backoff (useGlobalEvents), so a rejected tab
	// recovers once capacity frees.
	sub, unsub, err := s.broadcastHub.subscribeLimited()
	if err != nil {
		// Expected backpressure, not a failure: the marker keeps the
		// timing middleware at DEBUG so a reconnect storm cannot bury
		// genuine warnings. The hub-unavailable 503 above stays WARN.
		w.Header().Set(headerExpectedRejection, "sse-at-cap")
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	}
	defer unsub()

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	rc := http.NewResponseController(w)

	// Subscribe before asking clients to reconcile inbox changes they may
	// have missed, so the snapshot and this stream overlap without a gap.
	w.WriteHeader(http.StatusOK)
	if writeSSE(w, rc, []byte("event: ocman.inbox.changed\ndata: {}\n\n")) != nil {
		return
	}

	keepalive := time.NewTicker(sseKeepaliveInterval)
	defer keepalive.Stop()
	badgeTick := time.NewTicker(time.Second)
	defer badgeTick.Stop()

	ctx := r.Context()
	for {
		select {
		case <-ctx.Done():
			return
		case <-badgeTick.C:
			if s.writeNavBadgeRevision(w, rc) != nil {
				return
			}
		case <-keepalive.C:
			if writeSSE(w, rc, []byte(httpx.SSEKeepalive)) != nil {
				return
			}
		case <-sub.wake:
			// Coalesced last-write-wins events that didn't fit the buffer —
			// flush the freshest snapshot per key so state (e.g. the queue
			// list) is never lost under load. Buffered events are older than
			// any parked one for the same key, so write them first in one flush.
			batch := sub.takeBatch()
			if len(batch) > 0 {
				var payload []byte
				for _, ev := range batch {
					payload = append(payload, sseEventChunk(ev)...)
				}
				if writeSSE(w, rc, payload) != nil {
					return
				}
			}
		case ev, open := <-sub.ch:
			if !open || writeSSE(w, rc, sseEventChunk(ev)) != nil {
				return
			}
		}
	}
}
