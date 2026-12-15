package opencode

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"os"
	"time"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
)

// This file holds ocman's live view of which sessions are running a turn.
//
// The source of truth is the OpenCode instance itself, which exposes it two
// ways:
//
//	GET /session/status  ->  {"ses_...":{"type":"busy"}}
//	session.status event ->  {"properties":{"sessionID":"ses_...","status":{"type":"busy"}}}
//
// `SessionStatus` is `{type: "idle"} | {type: "busy"} | {type: "retry", ...}`;
// a session absent from the map has no turn in flight. The watcher seeds the
// registry from the snapshot when it connects to an instance and keeps it
// current from the event stream, so the view survives an ocman restart
// without ocman persisting a copy of state it does not own.
//
// Everything here is keyed by the instance port, so a departing process can
// have its entries dropped wholesale (see ClearSessionStatusForPort) rather
// than leaving sessions pinned "busy" forever.

// statusSnapshotTimeout bounds the seed fetch. The instance is local and the
// handler is a map read; a slow answer means the process is wedged, and the
// next reconnect will retry.
const statusSnapshotTimeout = 2 * time.Second

type liveStatusEntry struct {
	port   string
	busy   bool
	notice *db.SessionNotice
	// seq is the registry sequence at which this entry was written by an
	// event. A snapshot only overwrites entries with a lower seq than the
	// snapshot's token, so an event that raced the in-flight fetch is
	// never clobbered by the older truth it already superseded.
	seq uint64
}

type liveStatusRegistry struct {
	mu      platforms.ObservationMutex
	entries map[string]liveStatusEntry
	// seeded holds ports whose /session/status snapshot has been read.
	// Until a port is seeded, absence from entries proves nothing, so
	// TurnState reports TurnUnobserved rather than TurnSettled — without
	// that distinction a genuinely busy session would blink to "done"
	// every time the watcher reconnects.
	seeded map[string]uint64
	// portGen invalidates in-flight events from a stream whose port was
	// already removed. Mirrors livePromptRegistry.portGen.
	portGen map[string]uint64
	// disc resolves a session directory to the instance serving it.
	disc *Discovery
	// seq is a monotonic counter stamped onto every event-written entry.
	// Mirrors livePromptRegistry's version/applied pair, for the same
	// reason: reconciling a snapshot against a live stream needs to know
	// which of the two saw the world last.
	seq uint64
}

func newLiveStatusRegistry() *liveStatusRegistry {
	return &liveStatusRegistry{
		entries: make(map[string]liveStatusEntry),
		seeded:  make(map[string]uint64),
		portGen: make(map[string]uint64),
	}
}

// turnRunning reports whether an OpenCode SessionStatus type means a turn is
// in flight. "retry" is a provider backoff *within* a turn, so it counts as
// running; anything else ("idle", or a type added by a future OpenCode) does
// not.
func turnRunning(statusType string) bool {
	return statusType == "busy" || statusType == "retry"
}

// StatusPortGeneration returns (and initializes) the generation token for a
// port's status stream. Events carrying a stale token are dropped.
func (a *Adapter) StatusPortGeneration(port string) uint64 {
	if a == nil || a.turns == nil {
		return 0
	}
	a.turns.mu.Lock()
	defer a.turns.mu.Unlock()
	if a.turns.portGen[port] == 0 {
		a.turns.portGen[port] = 1
	}
	return a.turns.portGen[port]
}

// ObserveSessionStatus records one session.status event from an instance and
// reports whether its running state or retry notice changed.
func (a *Adapter) ObserveSessionStatus(port string, generation uint64, sessionID, statusType string, notices ...*db.SessionNotice) bool {
	if a == nil || a.turns == nil || sessionID == "" {
		return false
	}
	a.turns.mu.Lock()
	defer a.turns.mu.Unlock()
	if generation != 0 && a.turns.portGen[port] != generation {
		return false
	}
	previous, observed := a.turns.entries[sessionID]
	var notice *db.SessionNotice
	if statusType == "retry" && len(notices) > 0 {
		notice = notices[0]
	}
	a.turns.seq++
	// Idle is recorded rather than deleted so the entry keeps naming the
	// port that owns this session: that is what lets TurnState tell
	// "settled on a live instance" apart from "no instance at all".
	a.turns.entries[sessionID] = liveStatusEntry{
		port:   port,
		busy:   turnRunning(statusType),
		notice: notice,
		seq:    a.turns.seq,
	}
	a.bindActiveSessionPort(sessionID, port, statusType)
	return !observed || previous.port != port || previous.busy != turnRunning(statusType) || !sameNotice(previous.notice, notice)
}

// statusSeq reads the current sequence. Captured before a snapshot fetch so
// SeedSessionStatus can tell which entries an event has since superseded.
func (a *Adapter) statusSeq() uint64 {
	if a == nil || a.turns == nil {
		return 0
	}
	a.turns.mu.RLock()
	defer a.turns.mu.RUnlock()
	return a.turns.seq
}

// SeedSessionStatus replaces a port's view with a full snapshot and marks
// the port seeded.
//
// seq is the sequence captured *before* the snapshot was fetched. Entries an
// event wrote after that point are left alone: the stream is already
// connected when the snapshot is taken, so a buffered event can describe a
// transition the snapshot predates. Without the guard that event would be
// clobbered and the session could read settled while a turn runs, until the
// next transition happened to correct it. Pass 0 to keep every
// event-observed entry and replace only what an earlier snapshot wrote.
func (a *Adapter) SeedSessionStatus(port string, generation, seq uint64, statuses map[string]string, notices ...map[string]*db.SessionNotice) {
	if a == nil || a.turns == nil || port == "" {
		return
	}
	a.turns.mu.Lock()
	defer a.turns.mu.Unlock()
	if generation != 0 && a.turns.portGen[port] != generation {
		return
	}
	superseded := func(sessionID string) bool {
		return a.turns.entries[sessionID].seq > seq
	}
	for sessionID, entry := range a.turns.entries {
		if entry.port == port && !superseded(sessionID) {
			delete(a.turns.entries, sessionID)
		}
	}
	for sessionID, statusType := range statuses {
		if superseded(sessionID) {
			continue
		}
		entry := liveStatusEntry{port: port, busy: turnRunning(statusType)}
		if statusType == "retry" && len(notices) > 0 {
			entry.notice = notices[0][sessionID]
		}
		a.turns.entries[sessionID] = entry
		a.bindActiveSessionPort(sessionID, port, statusType)
	}
	a.turns.seeded[port] = a.turns.portGen[port]
}

// ClearSessionStatusForPort forgets everything learned from an instance that
// is no longer discoverable. Sessions it owned fall back to TurnUnobserved,
// which is what turns an unfinished turn into "interrupted".
func (a *Adapter) ClearSessionStatusForPort(port string) {
	if a == nil || a.turns == nil || port == "" {
		return
	}
	a.turns.mu.Lock()
	defer a.turns.mu.Unlock()
	if a.rt != nil {
		a.rt.forgetSessionsForPort(port)
	}
	a.turns.portGen[port]++
	delete(a.turns.seeded, port)
	for sessionID, entry := range a.turns.entries {
		if entry.port == port {
			delete(a.turns.entries, sessionID)
		}
	}
}

// turnState resolves the live turn state for one session. ports is the
// discovery map (directory -> port) so a worktree session folds onto the
// project instance that actually serves it.
func (r *liveStatusRegistry) turnState(sessionID, directory string, ports map[string]string) db.TurnState {
	return r.turnStateForPort(sessionID, r.disc.portForDirectory(ports, directory))
}

// turnStateForPort is turnState for callers that already resolved the
// instance port (the live detail path). An empty port means nothing live
// serves the session.
func (r *liveStatusRegistry) turnStateForPort(sessionID, port string) db.TurnState {
	if port == "" {
		return db.TurnUnobserved
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	if entry, ok := r.entries[sessionID]; ok && entry.port == port {
		if entry.busy {
			return db.TurnRunning
		}
		return db.TurnSettled
	}
	// The instance is up and we have read its snapshot, so a session it
	// does not list is not running.
	if _, ok := r.seeded[port]; ok {
		return db.TurnSettled
	}
	return db.TurnUnobserved
}

// settleStatus applies the live turn signal to an inferred status. A nil
// registry (test-constructed adapters) leaves the inference untouched.
func (a *Adapter) settleStatus(sessionID, directory string, inferred db.SessionStatus, ports map[string]string) db.SessionStatus {
	if a == nil || a.turns == nil {
		return inferred
	}
	return db.SettleSessionStatus(
		a.turns.turnState(sessionID, directory, ports),
		a.rt.directoryHasLivePort(ports, directory),
		inferred,
	)
}

// settleStatusOnPort is settleStatus for the live detail path, which has
// already resolved the instance port and therefore knows it is reachable.
func (a *Adapter) settleStatusOnPort(sessionID, port string, inferred db.SessionStatus) db.SessionStatus {
	if a == nil || a.turns == nil {
		return inferred
	}
	return db.SettleSessionStatus(a.turns.turnStateForPort(sessionID, port), port != "", inferred)
}

// SessionStatusOnPort returns the current settled status without fetching a
// full session detail. It is used to push idle transitions to the sidebar.
func (a *Adapter) SessionStatusOnPort(sessionID, port string) (db.SessionStatus, error) {
	status, err := a.db.GetSessionStatus(context.Background(), sessionID)
	if err != nil {
		return "", err
	}
	return a.settleStatusOnPort(sessionID, port, status), nil
}

// resolveSessionDirectory is replaceable in tests to count filesystem lookups.
var resolveSessionDirectory = normalizePortDirectory

// portForDirectory returns the instance port serving a session directory,
// folding a worktree back to its project root (worktree sessions run on the
// project's shared instance). Empty when nothing live serves it.
func (d *Discovery) portForDirectory(ports map[string]string, directory string) string {
	if port, ok := ports[resolveSessionDirectory(directory)]; ok {
		return port
	}
	if root := foldWorktreeToProjectRoot(directory); root != directory {
		if port := ports[resolveSessionDirectory(root)]; port != "" {
			return port
		}
	}
	return d.MachineServerPort()
}

// fetchSessionStatusSnapshot reads GET /session/status from one instance and
// flattens it to sessionID -> status type. OpenCode keeps status per
// directory, so an empty directory only covers the instance's launch
// directory; worktree sessions need their own directory-scoped read. The
// bool reports whether the snapshot can be trusted; on false the caller must
// not mark the port seeded, or every session on it would read as settled.
func (h *httpState) fetchSessionStatusSnapshot(ctx context.Context, port, directory string) (map[string]liveSessionStatus, bool) {
	requestCtx, cancel := context.WithTimeout(ctx, statusSnapshotTimeout)
	defer cancel()
	endpoint := fmt.Sprintf("http://127.0.0.1:%s/session/status", port)
	if directory != "" {
		endpoint += "?directory=" + url.QueryEscape(directory)
	}
	req, err := http.NewRequestWithContext(requestCtx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, false
	}
	resp, err := h.client().Do(req)
	if err != nil {
		return nil, false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, false
	}
	var raw map[string]liveSessionStatus
	if err := json.NewDecoder(resp.Body).Decode(&raw); err != nil {
		return nil, false
	}
	return raw, true
}

// statusActiveWindow bounds which worktree sessions get a scoped status read
// regardless of their stored status. A just-started turn infers as "done"
// (its last message is the user's prompt), so inferred status alone cannot
// pick the candidates after a restart. OpenCode boots an instance for every
// directory it is asked about (and never evicts it), so the set must stay
// bounded. Older sessions are still read when their last message leaves the
// turn open (see db.StatusCandidateDirectories).
// ponytail: an older user-last turn is not read; OpenCode writes the
// assistant message as soon as a step starts, so that state does not last.
const statusActiveWindow = 24 * time.Hour

// statusDirectories is the discovered roots plus every existing directory on
// this port that promptDirectories or db.StatusCandidateDirectories says may
// hold a running turn. Candidates are read straight from the tables, not the
// cached snapshot, which may predate a turn started while the watcher was
// away. Non-root candidates must still exist: OpenCode would boot state for
// a deleted worktree, and its failed read would block the whole seed. A
// table read failure is returned rather than degraded: seeding from an
// incomplete set would settle the busy worktree sessions it could not see.
func (a *Adapter) statusDirectories(port string, discovered []string) ([]string, error) {
	candidates := a.promptDirectories(port, discovered)
	if a.db != nil {
		recent, err := a.db.StatusCandidateDirectories(context.Background(), time.Now().Add(-statusActiveWindow).UnixMilli())
		if err != nil {
			return nil, err
		}
		candidates = append(candidates, recent...)
	}
	roots := make(map[string]bool, len(discovered))
	for _, directory := range discovered {
		roots[normalizePortDirectory(directory)] = true
	}
	out := append([]string(nil), discovered...)
	seen := maps.Clone(roots)
	for _, directory := range candidates {
		dir := normalizePortDirectory(directory)
		if seen[dir] || !roots[normalizePortDirectory(foldWorktreeToProjectRoot(directory))] {
			continue
		}
		if info, err := os.Stat(directory); err != nil || !info.IsDir() {
			continue
		}
		seen[dir] = true
		out = append(out, directory)
	}
	return out, nil
}

// SeedSessionStatusFromInstance fetches and applies one instance's status
// snapshot. Called by the event watcher each time it connects to a port.
//
// One instance serves the project root and every worktree session on it,
// but OpenCode scopes status per directory. The snapshot therefore merges
// the unscoped read with one read per statusDirectories candidate. Any
// failed read leaves the port unseeded.
func (a *Adapter) SeedSessionStatusFromInstance(ctx context.Context, port string, generation uint64, directories []string) bool {
	if a == nil || a.turns == nil || port == "" {
		return false
	}
	// Capture the sequence first: everything an event writes from here on
	// is newer than the snapshot we are about to read.
	seq := a.statusSeq()
	statuses, ok := a.fetchSessionStatusSnapshot(ctx, port, "")
	if !ok {
		return false
	}
	candidates, err := a.statusDirectories(port, directories)
	if err != nil {
		return false
	}
	// ponytail: sequential reads; candidates are only recently active directories.
	for _, directory := range candidates {
		scoped, ok := a.fetchSessionStatusSnapshot(ctx, port, directory)
		if !ok {
			return false
		}
		maps.Copy(statuses, scoped)
	}
	types := make(map[string]string, len(statuses))
	notices := make(map[string]*db.SessionNotice)
	for id, status := range statuses {
		types[id] = status.Type
		if status.Type == "retry" {
			notices[id] = RetryNotice(status.Message, status.Next, status.Attempt)
		}
	}
	a.SeedSessionStatus(port, generation, seq, types, notices)
	return true
}
