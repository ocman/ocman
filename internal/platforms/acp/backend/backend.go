// Package acpbackend serves an ACP agent's execution over the owner-local socket.
package acpbackend

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	acp "github.com/coder/acp-go-sdk"
	"github.com/google/uuid"
	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	acpexec "github.com/ocman/ocman/internal/platforms/acp"
	"github.com/ocman/ocman/internal/providerprotocol"
	"github.com/ocman/ocman/internal/providersupervisor"
	"golang.org/x/sys/unix"
)

const controlTimeout = 20 * time.Second

// Options binds one backend to an installed CLI and a native data directory.
// Unless the agent enforces writer exclusivity itself, Root must be exclusive to
// Ocman. Dir is the default workspace; Version is the CLI version.
type Options struct {
	Agent                                    Agent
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
	claiming map[string]bool // sessions with a running claim, guarded by mu
	prompts  *providersupervisor.PromptStore
	quota    acpexec.QuotaReader
	// reaperOwned, when set by tests, runs once stopIdle owns a session's op
	// and before it inspects or closes the child.
	reaperOwned func(*session)
	reaping     sync.Mutex // one reaper pass at a time, acquired before any session's op
}

type session struct {
	id, dir      string
	defaultModel string
	activeModel  string // last model configured on current client, guarded by backend.mu
	modelMixed   bool   // a refused model change was applied in part, guarded by backend.mu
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
	unclaimed    bool // started outside Ocman and not recorded yet, guarded by op
	retained     []settledTurn
	receipt      providerprotocol.HistoryConfirmation
	cost         snapshotCost // guarded by backend.mu
	replay       replayState  // guarded by backend.mu, used only with Agent.Replay
}

// Run serves a private Unix socket until ctx is cancelled. Listing and probing
// do not start the agent; only allocation or an explicit send can start it.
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

// openRoot makes sure the agent's data directory exists. A replaying agent runs
// on the user's own directory, which only the agent itself may create.
func openRoot(opts Options) error {
	if opts.Agent.Replay == nil {
		return os.MkdirAll(opts.Root, 0700)
	}
	info, err := os.Stat(opts.Root)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return fmt.Errorf("%s data directory %s does not exist; run %s once to create it", opts.Agent.Name, opts.Root, opts.Agent.Name)
	case err != nil:
		return fmt.Errorf("reading %s data directory: %w", opts.Agent.Name, err)
	case !info.IsDir():
		return fmt.Errorf("%s data directory %s is not a directory", opts.Agent.Name, opts.Root)
	}
	return nil
}

func open(ctx context.Context, opts Options) (*backend, *os.File, error) {
	if opts.CLI == "" || !filepath.IsAbs(opts.Root) || !filepath.IsAbs(opts.Dir) || !filepath.IsAbs(opts.Spool) || !filepath.IsAbs(opts.StateDir) {
		return nil, nil, errors.New("CLI and absolute root, workspace, state and spool paths are required")
	}
	// Preserve the configured path for the agent's launch arguments.
	// Canonicalization in the binding directory scopes durable ownership.
	opts.Root = filepath.Clean(opts.Root)
	if opts.Root == filepath.VolumeName(opts.Root)+string(filepath.Separator) {
		return nil, nil, errors.New("root must name an application data directory")
	}
	if err := openRoot(opts); err != nil {
		return nil, nil, err
	}
	var index History = noHistory{}
	if opts.Agent.Replay == nil {
		var err error
		if index, err = opts.Agent.OpenHistory(opts.Root); err != nil {
			return nil, nil, err
		}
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
		return nil, nil, fmt.Errorf("locking %s supervisor bindings: %w", opts.Agent.Name, err)
	}
	b := &backend{ctx: ctx, opts: opts, history: index, timings: defaultHistoryTimings, index: index, bindings: bindings,
		sessions: map[string]*session{}, claiming: map[string]bool{}}
	b.prompts = &providersupervisor.PromptStore{
		SupFunc:      func() *providersupervisor.Supervisor { return b.sup },
		PlatformName: opts.Agent.ID,
	}
	err = b.restore()
	if err == nil {
		b.sup = providersupervisor.New(providersupervisor.Backend{
			Hello: providerprotocol.Hello{ProtocolVersion: providerprotocol.CurrentVersion, PlatformID: opts.Agent.ID,
				CLIVersion: opts.Version, Capabilities: providerprotocol.Capabilities{Replay: true, HistoryConfirm: true, Account: true,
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
	b.mu.Unlock()
	b.closeIdleReplays()
	b.mu.Lock()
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
		slog.Warn("Closing agent history", "platform", b.opts.Agent.ID, "error", err)
	}
}

func (b *backend) launch(ctx context.Context, s *session) (*acpexec.Client, error) {
	options := acpexec.Options{
		MCP:     b.opts.MCP,
		Command: b.opts.Agent.Command(b.opts), Dir: s.dir, Stderr: os.Stderr,
	}
	if b.opts.Agent.Env != nil {
		options.Env = b.opts.Agent.Env(b.opts)
	}
	client, err := acpexec.Start(ctx, options, acpexec.Handlers{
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
	if err != nil || b.opts.Agent.Prepare == nil {
		return client, err
	}
	if err := b.opts.Agent.Prepare(ctx, client); err != nil {
		_ = client.Close()
		return nil, err
	}
	return client, nil
}

var sessionToken = regexp.MustCompile(`^session-[a-z0-9]+(-[a-z0-9]+)*$`)

// ValidID reports whether id can name a session Ocman records: a UUID, one
// behind an agent's own prefix, as in "sess_<uuid>", or the "session-" token
// some agents use instead. All are safe as a file name.
func ValidID(id string) bool {
	if len(id) <= 128 && sessionToken.MatchString(id) {
		return true
	}
	prefix, bare, prefixed := strings.Cut(id, "_")
	if !prefixed {
		bare = id
	} else if prefix == "" || len(prefix) > 16 || strings.ContainsFunc(prefix, func(r rune) bool { return r < 'a' || r > 'z' }) {
		return false
	}
	parsed, err := uuid.Parse(bare)
	return err == nil && parsed.String() == bare
}

func statusEvent(id string, status db.SessionStatus) providerprotocol.Event {
	return event("session.status", map[string]any{"sessionID": id, "status": map[string]any{"type": status}})
}
