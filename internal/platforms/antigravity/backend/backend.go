// Package backend serves Antigravity's ACP execution over the owner-local socket.
package backend

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"

	acp "github.com/coder/acp-go-sdk"
	"github.com/google/uuid"
	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	acpexec "github.com/ocman/ocman/internal/platforms/acp"
	antigravityhistory "github.com/ocman/ocman/internal/platforms/antigravity/history"
	"github.com/ocman/ocman/internal/providerprotocol"
	"github.com/ocman/ocman/internal/providersupervisor"
	"golang.org/x/sys/unix"
)

const platformID = "antigravity"
const controlTimeout = 20 * time.Second

// Options binds one backend to an installed CLI and an Ocman-exclusive native
// data directory. Standalone agy must not use Root: agy does not enforce writer
// exclusivity. Dir is the default workspace; Version is the CLI version.
type Options struct {
	CLI, Root, Dir, Spool, StateDir, Version string
	MCP                                      acpexec.MCPConfig
}

type backend struct {
	ctx     context.Context
	opts    Options
	sup     *providersupervisor.Supervisor
	history interface {
		HistorySnapshot(context.Context, string) (*db.HistorySnapshot, error)
	}
	timings  historyTimings
	index    io.Closer // the history index's private summary copy
	bindings string
	mu       sync.Mutex // acquired after the supervisor publishing lock, never before
	closing  bool
	work     sync.WaitGroup
	sessions map[string]*session
	prompts  *providersupervisor.PromptStore
	catalog  ModelCatalog
	// reaperOwned, when set by tests, runs once stopIdle owns a session's op
	// and before it inspects or closes the child.
	reaperOwned func(*session)
}

type session struct {
	id, dir      string
	defaultModel string
	activeModel  string // last model configured on current client, guarded by backend.mu
	created      int64
	updated      int64           // last activity timestamp in ms, guarded by backend.mu
	op           sync.Mutex      // serializes admission, load and abort
	ack          sync.Mutex      // fences acknowledgments against publishing idle
	deferredAck  uint64          // refused acknowledgment to complete once released, guarded by ack
	client       *acpexec.Client // assignment holds op and mu once published; shutdown reads under mu
	used         time.Time       // last observed activity of client, guarded by backend.mu
	freshUntil   time.Time       // fixed first-send protection deadline, guarded by backend.mu
	opHeld       bool            // atomic mirror of op ownership, guarded by backend.mu
	opReaping    chan struct{}   // non-nil while stopIdle owns op; closed after unlock, guarded by backend.mu
	turn         *turn           // guarded by backend.mu
	status       db.SessionStatus
	view         []messageView
	latest       messageView
	fresh        bool // true only for a native allocation in this process
	retained     []settledTurn
	receipt      providerprotocol.HistoryConfirmation
	cost         snapshotCost // guarded by backend.mu
}

// Run serves a private Unix socket until ctx is cancelled. Listing and probing
// do not start agy; only allocation or an explicit send can start it.
func Run(ctx context.Context, opts Options, socket string) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	b, lock, err := open(ctx, opts)
	if err != nil {
		return err
	}
	defer func() { _ = lock.Close() }()
	err = b.serveSocket(ctx, socket)
	cancel()
	b.stop()
	return err
}

func open(ctx context.Context, opts Options) (*backend, *os.File, error) {
	if opts.CLI == "" || !filepath.IsAbs(opts.Root) || !filepath.IsAbs(opts.Dir) || !filepath.IsAbs(opts.Spool) || !filepath.IsAbs(opts.StateDir) {
		return nil, nil, errors.New("CLI and absolute root, workspace, state and spool paths are required")
	}
	// Preserve the configured basename for app-data-dir, which is relative
	// to gemini-dir. Canonicalization in the index scopes durable ownership.
	opts.Root = filepath.Clean(opts.Root)
	if opts.Root == filepath.VolumeName(opts.Root)+string(filepath.Separator) {
		return nil, nil, errors.New("root must name an Antigravity application data directory")
	}
	if err := os.MkdirAll(opts.Root, 0700); err != nil {
		return nil, nil, err
	}
	index, err := antigravityhistory.NewIndex(opts.Root)
	if err != nil {
		return nil, nil, err
	}
	opened := false
	defer func() {
		if !opened {
			_ = index.Close()
		}
	}()
	bindings, err := bindingDirectory(opts.StateDir, opts.Root)
	if err != nil {
		return nil, nil, err
	}
	if err := os.MkdirAll(bindings, 0700); err != nil {
		return nil, nil, err
	}
	lock, err := os.OpenFile(filepath.Join(bindings, "lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, nil, err
	}
	if err := unix.Flock(int(lock.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		_ = lock.Close()
		return nil, nil, fmt.Errorf("locking Antigravity supervisor bindings: %w", err)
	}
	b := &backend{ctx: ctx, opts: opts, history: index, timings: defaultHistoryTimings, index: index, bindings: bindings,
		sessions: map[string]*session{}}
	b.prompts = &providersupervisor.PromptStore{
		SupFunc:      func() *providersupervisor.Supervisor { return b.sup },
		PlatformName: "antigravity",
	}
	err = b.restore()
	if err == nil {
		b.sup = providersupervisor.New(providersupervisor.Backend{
			Hello: providerprotocol.Hello{ProtocolVersion: providerprotocol.CurrentVersion, PlatformID: platformID,
				CLIVersion: opts.Version, Capabilities: providerprotocol.Capabilities{Replay: true, HistoryConfirm: true,
					Capabilities: platforms.Capabilities{Composer: true, Events: true, Abort: true,
						RespondPermission: true, RespondQuestion: true, ExactPatterns: true, PermissionRules: true,
						ModelCatalog: true}}},
			Handler: http.HandlerFunc(b.serve), Snapshot: b.snapshot,
		})
	}
	if err != nil {
		_ = lock.Close()
		return nil, nil, err
	}
	opened = true
	return b, lock, nil
}

func (b *backend) enter() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closing {
		return false
	}
	b.work.Add(1)
	return true
}

func (b *backend) stop() {
	b.mu.Lock()
	b.closing = true
	var clients []*acpexec.Client
	for _, s := range b.sessions {
		if s.client != nil {
			clients = append(clients, s.client)
		}
	}
	b.mu.Unlock()
	for _, c := range clients {
		_ = c.Close()
	}
	b.work.Wait()
	for _, s := range b.sessions {
		if s.client != nil {
			_ = s.client.Close()
		}
	}
	if err := b.index.Close(); err != nil {
		slog.Warn("Removing Antigravity summary index copy", "error", err)
	}
}

func (b *backend) launch(ctx context.Context, s *session) (*acpexec.Client, error) {
	return acpexec.Start(ctx, acpexec.Options{
		MCP: b.opts.MCP,
		Command: acpexec.Command{Executable: b.opts.CLI, Args: []string{
			"acp", "--gemini-dir", filepath.Dir(b.opts.Root), "--app-data-dir", filepath.Base(b.opts.Root),
		}}, Dir: s.dir, Stderr: os.Stderr,
	}, acpexec.Handlers{
		Update: func(ctx context.Context, p acp.SessionNotification) error { return b.update(s, p) },
		Notice: func(n acpexec.NoticeNotification) {
			b.mu.Lock()
			match := n.SessionID == s.id
			b.mu.Unlock()
			if match {
				acpexec.PublishNotice(n, b.sup.PublishNotice)
			}
		},
		Plan: func(_ context.Context, p providerprotocol.SessionPlanEvent) error {
			b.mu.Lock()
			match := p.SessionID == s.id
			b.mu.Unlock()
			if !match {
				return nil
			}
			return acpexec.PublishPlan(p, b.sup.Publish)
		},
		Compaction: func(_ context.Context, p providerprotocol.SessionCompactionEvent) error {
			b.mu.Lock()
			match := p.SessionID == s.id
			b.mu.Unlock()
			if !match {
				return nil
			}
			return acpexec.PublishCompaction(p, b.sup.Publish)
		},
		Permission: func(ctx context.Context, p acp.RequestPermissionRequest) (acp.RequestPermissionResponse, error) {
			return b.permission(ctx, s, p)
		},
		Elicitation: func(ctx context.Context, p acpexec.ElicitationRequest) (acp.CreateElicitationResponse, error) {
			return b.elicit(ctx, s, p)
		},
	})
}

func validID(id string) bool {
	parsed, err := uuid.Parse(id)
	return err == nil && parsed.String() == id
}

func statusEvent(id string, status db.SessionStatus) providerprotocol.Event {
	return event("session.status", map[string]any{"sessionID": id, "status": map[string]any{"type": status}})
}
