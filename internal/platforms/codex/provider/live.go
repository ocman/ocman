package codexprovider

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"sync"

	log "github.com/sirupsen/logrus"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	acpexec "github.com/ocman/ocman/internal/platforms/acp"
	codexappserver "github.com/ocman/ocman/internal/platforms/codex/appserver"
	"github.com/ocman/ocman/internal/providerprotocol"
	"github.com/ocman/ocman/internal/providersupervisor"
)

// Options configures a Codex supervisor.
type Options struct {
	ConnectionAccount bool            // named accounts reject project configuration at execution admission
	CLI               string          // codex executable
	Env               []string        // child environment; nil inherits this process's
	Dir               string          // app-server working directory, the project root
	Version           string          // ocman version reported as clientInfo
	ACPCommand        acpexec.Command // installed adapter; empty uses codex-acp
	Home              string          // canonical Codex home shared with native history
	MCP               acpexec.MCPConfig
	// Start connects the native reader. Nil spawns CLI; tests attach a fake.
	Start func(context.Context) (*codexappserver.Client, error)
}

// Capabilities are what a Codex supervisor offers. Rulesets live in ocman
// (provider.Rules), never in the supervisor, which answers the rules routes
// with 501. Revert is not offered: thread/revert drops history without
// restoring files and has no redo. Codex has no switchable main agents.
func Capabilities() providerprotocol.Capabilities {
	return providerprotocol.Capabilities{Rename: true, NativeWork: true, Account: true, Capabilities: platforms.Capabilities{
		Composer: true, Abort: true, Events: true, RespondPermission: true, RespondQuestion: true,
		AutoApprove: true, PushPrompts: true, PermissionRules: true, ModelCatalog: true,
		Compact: true, Fork: true, SlashCommands: true, FileChanges: true, SessionInfo: true}}
}

// NewSupervisor serves Codex threads over the provider protocol. One
// ACP adapter hosts every thread the supervisor drives; it starts on
// first use and again after it exits.
// The unnamed argument is the launcher's --spool directory, which is unused:
// events are retained in memory.
func NewSupervisor(ctx context.Context, opts Options, _ string) (*providersupervisor.Supervisor, error) {
	sup, _, err := newSupervisor(ctx, opts, "")
	return sup, err
}

func newSupervisor(ctx context.Context, opts Options, _ string) (*providersupervisor.Supervisor, *backend, error) {
	b := &backend{opts: opts, ctx: ctx, sessions: map[string]*session{}}
	b.prompts = &providersupervisor.PromptStore{
		SupFunc:      func() *providersupervisor.Supervisor { return b.sup },
		PlatformName: "codex",
	}
	b.acp = newACPExecution(b)
	sup := providersupervisor.New(providersupervisor.Backend{
		Hello: providerprotocol.Hello{ProtocolVersion: providerprotocol.CurrentVersion, PlatformID: PlatformID, CLIVersion: cliVersion(opts),
			Capabilities: Capabilities()},
		Handler:  b,
		Snapshot: func(_ context.Context, id string) ([]providerprotocol.Event, error) { return b.snapshot(id), nil },
	})
	b.sup = sup
	go func() {
		<-ctx.Done()
		b.closeClient()
	}()
	return sup, b, nil
}

// backend is the Codex half of the supervisor. Lock order: the supervisor's
// publishing lock, then mu; nothing holding mu calls into the supervisor or
// the app-server.
type backend struct {
	opts Options
	ctx  context.Context
	sup  *providersupervisor.Supervisor
	acp  *acpExecution

	startMu sync.Mutex // serializes app-server starts

	mu       sync.Mutex
	client   *codexappserver.Client
	gen      uint64 // client generation; events of older clients are dropped
	sessions map[string]*session
	prompts  *providersupervisor.PromptStore
}

// session is one thread this supervisor has driven or observed.
type session struct {
	sendMu          sync.Mutex
	loadMu          sync.Mutex // all callers share one resume per connection
	provider, model string
	dir             string
	title           string
	accepted        uint64 // turns admitted (BeginTurn)
	running         bool   // admitted and not settled
	status          db.SessionStatus
	view            []viewEntry
	metadata        db.Session // native child identity, never application ancestry
}

type viewEntry struct {
	key   string
	event providerprotocol.Event
	part  map[string]any // a streamed part as published, see publishPart
}

func cliVersion(opts Options) string {
	if opts.CLI == "" {
		return "unavailable"
	}
	return codexVersion(opts.CLI)
}

// conn returns the running app-server, starting one when none is.
func (b *backend) conn(ctx context.Context) (*codexappserver.Client, uint64, error) {
	b.startMu.Lock()
	defer b.startMu.Unlock()
	b.mu.Lock()
	c, gen := b.client, b.gen
	b.mu.Unlock()
	if c != nil {
		select {
		case <-c.Done():
			b.retire(gen, c.Err())
			_ = c.Close()
		default:
			return c, gen, nil
		}
	}
	b.mu.Lock()
	b.gen++
	gen = b.gen
	b.mu.Unlock()
	start := b.opts.Start
	if start == nil {
		start = b.spawn
	}
	c, err := start(ctx)
	if err != nil {
		return nil, 0, fmt.Errorf("starting codex app-server: %w", err)
	}
	b.mu.Lock()
	b.client = c
	b.mu.Unlock()
	go func() {
		<-c.Done()
		b.lost(gen, c.Err())
		_ = c.Close()
	}()
	return c, gen, nil
}

func (b *backend) spawn(ctx context.Context) (*codexappserver.Client, error) {
	return codexappserver.Start(ctx, codexappserver.Options{CLI: b.opts.CLI, Env: b.opts.Env, Dir: b.opts.Dir,
		Client: codexappserver.ClientInfo{Name: "ocman", Title: "ocman", Version: b.opts.Version}, ExperimentalAPI: true, Stderr: os.Stderr})
}

func (b *backend) closeClient() {
	if b.acp != nil {
		b.acp.close()
	}
	b.mu.Lock()
	c := b.client
	b.mu.Unlock()
	if c != nil {
		_ = c.Close()
	}
}

// lost handles an app-server exit: its threads are no longer loaded, its
// prompts can never be answered and its running turns cannot finish.
func (b *backend) lost(gen uint64, err error) {
	b.startMu.Lock()
	defer b.startMu.Unlock()
	b.retire(gen, err)
}

func (b *backend) retire(gen uint64, _ error) {
	b.mu.Lock()
	if gen != b.gen || b.client == nil {
		b.mu.Unlock()
		return
	}
	// Native reader loss never settles the independently owned ACP turn.
	b.client = nil
	b.mu.Unlock()
}

// apply runs under the supervisor's publishing lock, so snapshots and the
// event stream agree.
func (b *backend) apply(id, key string, event providerprotocol.Event) {
	b.applyEntry(id, viewEntry{key: key, event: event})
}

func (b *backend) applyEntry(id string, entry viewEntry) {
	event := entry.event
	b.mu.Lock()
	defer b.mu.Unlock()
	s := b.sessionLocked(id)
	switch event.Type {
	case "session.status":
		var p struct {
			Status struct {
				Type string `json:"type"`
			} `json:"status"`
		}
		_ = json.Unmarshal(event.Properties, &p)
		if p.Status.Type == string(db.StatusBusy) {
			s.view = nil
		}
		s.status = db.SessionStatus(p.Status.Type)
	case "message.removed":
		s.forget(event.Properties)
	case "session.idle":
		s.running = false
		if s.status != db.StatusError && s.status != db.StatusInterrupted {
			s.status = db.StatusDone
		}
	}
	if entry.key != "" {
		s.record(entry)
	}
}

func (s *session) record(entry viewEntry) {
	for i, v := range s.view {
		if v.key == entry.key {
			s.view[i] = entry
			return
		}
	}
	s.view = append(s.view, entry)
}

func (s *session) viewPart(key string) map[string]any {
	for _, v := range s.view {
		if v.key == key {
			return v.part
		}
	}
	return nil
}

func (b *backend) sessionLocked(id string) *session {
	s := b.sessions[id]
	if s == nil {
		s = &session{}
		b.sessions[id] = s
	}
	return s
}

// snapshot returns the current turn's upserts and status (Backend.Snapshot).
func (b *backend) snapshot(id string) []providerprotocol.Event {
	b.mu.Lock()
	defer b.mu.Unlock()
	s := b.sessions[id]
	if s == nil {
		return []providerprotocol.Event{}
	}
	events := make([]providerprotocol.Event, 0, len(s.view)+1)
	for _, v := range s.view {
		events = append(events, v.event)
	}
	if s.status != "" && s.status != db.StatusDone {
		props, _ := json.Marshal(map[string]any{"sessionID": id, "status": map[string]any{"type": s.status}})
		events = append(events, providerprotocol.Event{Type: "session.status", Properties: props})
	}
	if !s.running && (s.status == db.StatusDone || s.status == db.StatusError || s.status == db.StatusInterrupted) {
		props, _ := json.Marshal(map[string]any{"sessionID": id})
		events = append(events, providerprotocol.Event{Type: "session.idle", Properties: props})
	}
	return events
}

// publishMessage upserts a message and its parts.
func (b *backend) publishMessage(id string, info map[string]any, parts []map[string]any) error {
	if info != nil {
		if err := b.emit(id, "m:"+info["id"].(string), "message.updated", map[string]any{"info": info}); err != nil {
			return err
		}
	}
	for _, part := range parts {
		if err := b.publishPart(id, part); err != nil {
			return err
		}
	}
	return nil
}

// errorMessage shows a turn failure that Codex reported outside an item.
func (b *backend) errorMessage(id, text string) {
	ts := now()
	info := map[string]any{"id": fmt.Sprintf("msg_err_%s_%d", id, ts), "sessionID": id, "role": "assistant",
		"time":  map[string]any{"created": ts, "completed": ts},
		"error": map[string]any{"name": "UnknownError", "data": map[string]any{"message": text}}}
	if err := b.publishMessage(id, info, nil); err != nil {
		log.WithError(err).WithField("native_session_id", id).Error("codex: a turn's failure message was refused")
	}
}
