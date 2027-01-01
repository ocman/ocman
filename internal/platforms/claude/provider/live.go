package claudeprovider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	log "github.com/sirupsen/logrus"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/providerprotocol"
	"github.com/ocman/ocman/internal/providersupervisor"
)

// TestedCLI lists versions with recorded stream-json/control fixtures under
// internal/platforms/claude/provider/testdata/<version>/; it is evidence, not a launch gate.
var TestedCLI = []string{"2.1.220"}

// checkCLI requires an installed CLI without rejecting automatic updates.
func checkCLI(version string) error {
	tested := strings.Join(TestedCLI, ", ")
	if version == "unavailable" {
		return fmt.Errorf("claude CLI not found: install Claude Code %s", tested)
	}
	return nil
}

// owned is a session ocman launched or adopted when continuing its transcript.
type owned struct {
	Directory   string `json:"directory"`
	ProjectRoot string `json:"projectRoot,omitempty"`
	Title       string `json:"title,omitempty"`
	Created     int64  `json:"created"`
	Started     bool   `json:"started,omitempty"` // a turn completed: claude has a transcript to --resume
	ForkOf      string `json:"forkOf,omitempty"`  // first spawn forks this session
	// TitlePending is a rename not yet written to the transcript.
	TitlePending bool `json:"titlePending,omitempty"`
	// Config is the Claude config directory (CLAUDE_CONFIG_DIR) it was
	// launched under: its transcript lives in that configuration's history.
	Config     string `json:"config,omitempty"`
	NativeMode string `json:"nativeMode,omitempty"`
	// Effort is the last selected reasoning effort. The CLI takes it only at
	// launch, so turns that preserve selections need it for every relaunch.
	Effort string `json:"effort,omitempty"`
}

// foreign reports a session launched under another Claude configuration: its
// transcript is not in this one's history, so it is listed read-only and is
// never resumed here; switching back makes it drivable again. Sessions
// recorded before configurations were tracked carry none and count as this
// configuration's.
func (l *live) foreign(o *owned) bool {
	return o != nil && o.Config != "" && filepath.Clean(o.Config) != filepath.Clean(l.opts.ConfigDir)
}

func (l *live) foreignError(o owned) error {
	return providersupervisor.WithStatus(http.StatusForbidden, fmt.Errorf("this Claude session was started under Claude configuration %s and is unavailable under %s", o.Config, l.opts.ConfigDir))
}

var errReadOnly = errors.New("this Claude session cannot be continued as an independent conversation")

// live is the interactive half of the provider: owned sessions, their
// claude children and the per-session view served as snapshots.
type live struct {
	sup          *providersupervisor.Supervisor
	idx          *Index
	opts         Options
	versionErr   error
	nativeAuto   bool
	nativeModeMu sync.Mutex
	account      *account // subscription and observed rate-limit windows (FR-7)
	cmds         *commands

	mu        sync.Mutex
	slots     *sync.Cond // signalled when a child exits or a turn ends
	owned     map[string]*owned
	ownedData []byte // file content owned was decoded from, nil after a change
	procs     map[string]*proc
	status    map[string]db.Session // Status and ResetsAt from the process
	view      map[string][]viewEntry
	prompts   *providersupervisor.PromptStore // unanswered can_use_tool requests, by ocman prompt id
	hooks     map[string]hookState            // terminal sessions' hook-reported status (FR-6)
	waits     map[string]map[*waitTicket]bool // turns not yet written to a child
	tails     map[string]chan struct{}        // closed when the session's last turn was written
	subs      map[string][]string             // subagent sessions streamed in a session's turn
	subagents map[string]subagentSession      // verified runtime metadata, never independently drivable
	accepted  map[string]uint64               // turns accepted per session (BeginTurn), see settle
	deferred  map[string]db.SessionStatus     // a settle held back only by its own input's wait ticket
	// unrecorded sessions have a transcript whose ownership update failed.
	unrecorded map[string]bool
	children   int    // claude children started and not yet reaped
	spawned    uint64 // claude children ever started; numbers proc.seq
	// retiring holds stopped children until read() reaps them: out of the
	// reusable pool, but still able to run their session's schedules.
	retiring map[*proc]bool
	yield    *os.File // held yield lock (claimYieldLocked)
	// ctx ends when the live is stopped (provider shutdown or the test
	// harness tearing it down).
	ctx  context.Context
	stop context.CancelFunc
}

type viewEntry struct {
	key   string
	event providerprotocol.Event
	part  map[string]any // a streamed part as published, see publishPart
}

func newLive(idx *Index, opts Options, version string) *live {
	l := &live{idx: idx, opts: opts, versionErr: checkCLI(version), account: newAccount(opts), owned: map[string]*owned{},
		procs: map[string]*proc{}, status: map[string]db.Session{}, view: map[string][]viewEntry{}, hooks: map[string]hookState{},
		waits: map[string]map[*waitTicket]bool{}, tails: map[string]chan struct{}{}, subs: map[string][]string{}, subagents: map[string]subagentSession{}, accepted: map[string]uint64{},
		deferred: map[string]db.SessionStatus{}, unrecorded: map[string]bool{}}
	l.prompts = &providersupervisor.PromptStore{
		SupFunc:      func() *providersupervisor.Supervisor { return l.sup },
		PlatformName: "claude",
		OnRecorded:   func(pr *providersupervisor.Prompt) { l.settleIfDeferred(pr.SessionID) },
		OnHook:       testHook,
	}
	l.cmds = newCommands(opts)
	l.nativeAuto = supportsNativeAuto(version)
	l.ctx, l.stop = context.WithCancel(context.Background())
	l.slots = sync.NewCond(&l.mu)
	l.syncOwnedLocked()
	return l
}

// emit publishes one v1 event and records it in the session's view. key
// identifies the upsert (message or part id); empty keys are not retained.
func (l *live) emit(id, key, typ string, props any) {
	if err := l.tryEmit(id, key, typ, props); err != nil {
		l.publishFailed(id, err)
	}
}

// tryEmit is emit for a caller that handles a refusal itself.
func (l *live) tryEmit(id, key, typ string, props any) error {
	data, err := json.Marshal(props)
	if err != nil {
		return err
	}
	event := providerprotocol.Event{Type: typ, Properties: data}
	return l.sup.Publish(event, func() { l.apply(id, key, event) })
}

// publishFailed handles an event the supervisor refused: no consumer will ever
// see it, so the turn it belongs to cannot go on (a prompt nobody sees would
// wait forever). Its child is killed, which cancels its prompts, and latched so
// the turn ends as failed even if its result still arrives. The latch is the
// child's, not the session's: a turn admitted meanwhile gets its own child.
func (l *live) publishFailed(id string, err error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	root := id
	for parent, children := range l.subs {
		if slices.Contains(children, id) {
			root = parent
		}
	}
	log.WithError(err).WithField("native_session_id", root).Error("claude: an event was refused; failing the turn")
	if p := l.procs[root]; p != nil && p.busy {
		p.refused = err
		_ = p.cmd.Process.Kill()
	}
}

// apply runs under the supervisor's publishing lock, so snapshots and the
// event stream agree. Lock order is always supervisor, then l.mu.
func (l *live) apply(id, key string, event providerprotocol.Event) {
	l.mu.Lock()
	defer l.mu.Unlock()
	switch event.Type {
	case "session.status":
		var p struct {
			Status struct {
				Type     string `json:"type"`
				ResetsAt int64  `json:"resetsAt"`
			} `json:"status"`
		}
		_ = json.Unmarshal(event.Properties, &p)
		if p.Status.Type == "busy" {
			l.clearViewLocked(id)
		}
		l.status[id] = db.Session{Status: db.SessionStatus(p.Status.Type), ResetsAt: p.Status.ResetsAt}
	case "session.idle":
		// The idle edge keeps a failed turn's terminal status.
		if st := l.status[id].Status; st != db.StatusError && st != db.StatusInterrupted {
			l.status[id] = db.Session{Status: db.StatusDone}
		}
		l.reclaimChildLocked(id)
	}
	if key != "" {
		l.recordLocked(id, viewEntry{key: key, event: event})
	}
}

func (l *live) recordLocked(id string, entry viewEntry) {
	for i, v := range l.view[id] {
		if v.key == entry.key {
			l.view[id][i] = entry
			return
		}
	}
	l.view[id] = append(l.view[id], entry)
}

// clearViewLocked drops this session's previous turn, not its children's views.
func (l *live) clearViewLocked(id string) {
	l.view[id] = nil
	// Child snapshots remain available until their own next busy edge. A new
	// parent turn does not prove their transcripts have been ingested yet.
	delete(l.subs, id)
}

// snapshot returns the current turn's upserts and status (Backend.Snapshot).
func (l *live) snapshot(id string) []providerprotocol.Event {
	l.mu.Lock()
	defer l.mu.Unlock()
	events := make([]providerprotocol.Event, 0, len(l.view[id])+1)
	for _, v := range l.view[id] {
		events = append(events, v.event)
	}
	s, ok := l.status[id]
	if ok && s.Status != db.StatusDone {
		props, _ := json.Marshal(map[string]any{"sessionID": id, "status": map[string]any{"type": s.Status, "resetsAt": s.ResetsAt}})
		events = append(events, providerprotocol.Event{Type: "session.status", Properties: props})
	}
	// A settled turn's idle edge precedes the snapshot's cursor: a browser
	// that read busy before it ended learns the turn is over from here.
	p := l.procs[id]
	count := 0
	if p != nil {
		count = len(p.tasks)
	}
	events = append(events, backgroundCountEvent(id, count, backgroundDetails(p)))
	if ok && (s.Status == db.StatusDone || s.Status == db.StatusError) && len(l.waits[id]) == 0 && (p == nil || !p.busy) {
		props, _ := json.Marshal(map[string]any{"sessionID": id})
		events = append(events, providerprotocol.Event{Type: "session.idle", Properties: props})
	}
	return events
}

// overlay applies the process's status to an indexed session (AD-10).
func (l *live) overlay(s *db.Session) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.syncOwnedLocked()
	l.overlayLocked(s)
}

func (l *live) overlayLocked(s *db.Session) {
	// The process settled the turn, so its status is authoritative, done
	// included: an aborted turn's unfinished transcript is not interrupted.
	if st, ok := l.status[s.ID]; ok && st.Status != "" {
		s.Status, s.ResetsAt = st.Status, st.ResetsAt
	}
	l.overlayHookLocked(s)
	o := l.owned[s.ID]
	// Existing root transcripts can be adopted on the next send. Another
	// configuration's managed sessions still cannot be resumed here.
	s.LiveConnection = !l.foreign(o) && (o != nil || l.resumable(s))
	// ocman's title (create or rename) wins over the transcript's first
	// prompt, so a rename made before claude wrote the transcript holds.
	if o != nil && o.Title != "" {
		s.Title = o.Title
	}
}

// pending lists owned sessions with no transcript yet: a new session is
// visible before claude writes its first line.
func (l *live) pending(indexed map[string]bool, dir string) []db.Session {
	return l.overlayAndPending(nil, indexed, dir)
}

// runtimePending is the supervisor's runtime inventory. A started session
// without a transcript had it pruned unless this process is tracking it:
// every supervisor shares ownership, so listing it would claim it everywhere.
func (l *live) runtimePending(dir string) []db.Session {
	rows := l.pending(nil, dir)
	l.mu.Lock()
	defer l.mu.Unlock()
	out := rows[:0]
	for _, s := range rows {
		if o := l.owned[s.ID]; o != nil && o.Started {
			if _, tracked := l.status[s.ID]; !tracked {
				continue
			}
		}
		out = append(out, s)
	}
	return out
}

func (l *live) overlayAndPending(sessions []db.Session, indexed map[string]bool, dir string) []db.Session {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.syncOwnedLocked()
	for i := range sessions {
		l.overlayLocked(&sessions[i])
	}
	for id, o := range l.owned {
		// Another configuration's sessions have their history there.
		if !indexed[id] && !l.foreign(o) && (dir == "" || dir == o.Directory) {
			s := db.Session{ID: id, Title: o.Title, Directory: o.Directory, TimeCreated: o.Created, TimeUpdated: o.Created, Status: db.StatusDone}
			l.overlayLocked(&s)
			sessions = append(sessions, s)
		}
	}
	for id, child := range l.subagents {
		if !indexed[id] && !l.foreign(l.owned[child.root]) && (dir == "" || dir == child.session.Directory) {
			s := child.session
			l.overlayLocked(&s)
			sessions = append(sessions, s)
		}
	}
	return sessions
}

func (l *live) ownedSession(id string) (owned, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.syncOwnedLocked()
	o := l.owned[id]
	if o == nil {
		return owned{}, false
	}
	return *o, true
}

func now() int64 { return time.Now().UnixMilli() }

// statuses lists the sessions whose status this process settled
// (GET /sessions?live=1). The dashboard overlays
// them on the browsing list: they survive a dashboard restart, while the
// adapter's event-fed cache only holds turns replayed since it connected.
func (l *live) statuses() []db.Session {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make([]db.Session, 0, len(l.status))
	for id, s := range l.status {
		out = append(out, db.Session{ID: id, Status: s.Status, ResetsAt: s.ResetsAt})
	}
	return out
}
