package codexprovider

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	acp "github.com/coder/acp-go-sdk"
	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	acpexec "github.com/ocman/ocman/internal/platforms/acp"
	codexappserver "github.com/ocman/ocman/internal/platforms/codex/appserver"
	"github.com/ocman/ocman/internal/providerprotocol"
	"github.com/ocman/ocman/internal/providersupervisor"
)

type sessionConfig struct {
	model     string
	reasoning string
}

const modelCacheTTL = 5 * time.Minute

// acpExecution owns the sole execution connection. backend.conn remains a
// separate native reader; it must never load these threads for execution.
type acpExecution struct {
	b            *backend
	quota        acpexec.QuotaReader
	usage        rolloutUsageCache
	startMu      sync.Mutex
	mu           sync.Mutex
	client       *acpexec.Client
	install      codexInstall // installation used by client
	adapter      codexInstall // adapter used by client
	refused      codexInstall // newer adapter that failed to start, guarded by startMu
	refusedAt    time.Time
	leases       int // in-flight execution operations, protected by mu
	loaded       map[string]bool
	loading      map[string]bool // verified roots whose resume notifications precede the response
	fresh        map[string]bool
	generation   uint64
	admitMu      sync.Mutex // orders a prompt and a turn Codex starts itself
	turns        map[string]*acpTurn
	held         map[string]*heldUpdates       // updates awaiting the previous turn's settlement
	children     map[string]acpChild           // ACP ID to proven native identity
	proofQueues  map[string]*rootProofQueue    // per-root FIFO queues when a child's native proof is pending
	childChanged chan struct{}                 // wakes interactions queued behind native identity proof
	commands     map[string]advertisedCommands // latest commands by ACP root session
	commandSeq   uint64
	configured   map[string]sessionConfig // last-applied config per loaded session
	models       []codexappserver.Model
	modelsAt     time.Time
}

type acpTurn struct {
	mu         sync.Mutex // converter updates and final native reconciliation
	admission  uint64
	conv       *Converter
	items      map[string]*acpItem
	started    int64
	baseUser   string
	baseTurn   string
	nativeID   string
	failed     bool
	cancelled  bool
	userSeeded bool
	command    bool
	fresh      bool          // the thread has no native history yet
	autonomous bool          // started by Codex, not by a prompt
	ended      chan struct{} // closed when Codex reports an autonomous turn over
	// Protected by acpExecution.mu.
	idle         bool                     // the thread went idle while the prompt was open
	next         *acp.SessionNotification // start of a turn after that idle
	threadFailed bool                     // the thread ended an autonomous turn with a system error
	returned     bool                     // the turn ended and is settling
	aborted      bool                     // the user stopped it
	title        string                   // requested title to persist once a fresh thread materializes
	// Native user seeding polls history off the shared ACP notification
	// goroutine. Items recorded meanwhile wait in buffered, in first-seen order.
	buffered   []string
	seedDone   chan struct{} // closed when seeding finishes; nil until started
	seedCancel context.CancelFunc
	err        error // session-scoped failure detected outside an ACP callback
}

func newACPExecution(b *backend) *acpExecution {
	return &acpExecution{b: b, loaded: map[string]bool{}, loading: map[string]bool{}, fresh: map[string]bool{}, turns: map[string]*acpTurn{}, held: map[string]*heldUpdates{}, children: map[string]acpChild{}, proofQueues: map[string]*rootProofQueue{}, childChanged: make(chan struct{}), commands: map[string]advertisedCommands{}, configured: map[string]sessionConfig{}}
}

// acquire prevents a live but stale writer from being replaced while it is
// handling the returned operation. Controls may use the existing stale writer
// so the user can finish or stop work that was already started there.
func (a *acpExecution) acquire(ctx context.Context, control bool) (*acpexec.Client, func(), error) {
	a.startMu.Lock()
	defer a.startMu.Unlock()
	if a.b.ctx.Err() != nil {
		return nil, nil, a.b.ctx.Err()
	}
	c, err := a.connectionLocked(ctx, control)
	if err != nil {
		return nil, nil, err
	}
	a.mu.Lock()
	a.leases++
	a.mu.Unlock()
	return c, func() {
		a.mu.Lock()
		a.leases--
		a.mu.Unlock()
	}, nil
}

func (a *acpExecution) connectionLocked(ctx context.Context, control bool) (*acpexec.Client, error) {
	a.mu.Lock()
	c, generation, launch, adapterLaunch := a.client, a.generation, a.install, a.adapter
	a.mu.Unlock()
	installed, installErr := inspectCodexInstall(a.b.opts.CLI)
	adapter, adapterErr := inspectCodexInstall(a.adapterExecutable())
	if c != nil {
		select {
		case <-c.Done():
		default:
			if control {
				return c, nil
			}
			if installErr == nil && launch.same(installed) {
				if adapterErr != nil || adapterLaunch.same(adapter) {
					return c, nil
				}
				return a.replaceAdapter(ctx, c, generation, installed, adapter), nil
			}
			if installErr != nil {
				return nil, unavailableCodexInstall(installErr)
			}
			if err := a.checkUpgradeIdle(ctx); err != nil {
				return nil, err
			}
		}
		a.retire(c, generation)
	}
	if installErr != nil {
		return nil, unavailableCodexInstall(installErr)
	}
	return a.start(ctx, installed, adapter)
}

// retire stops a client. The caller holds startMu.
func (a *acpExecution) retire(c *acpexec.Client, generation uint64) {
	_ = c.Close()
	a.retireChildrenLocked(generation)
	a.mu.Lock()
	a.client = nil
	a.mu.Unlock()
}

func (a *acpExecution) start(ctx context.Context, installed, adapter codexInstall) (*acpexec.Client, error) {
	var generation atomic.Uint64
	generation.Store(a.nextGeneration())
	c, err := a.dial(ctx, &generation)
	if err != nil {
		return nil, err
	}
	a.publish(c, generation.Load(), installed, adapter)
	return c, nil
}

// nextGeneration makes callbacks of every earlier client stale.
func (a *acpExecution) nextGeneration() uint64 {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.generation++
	a.commands = map[string]advertisedCommands{}
	return a.generation
}

// dial starts an adapter without making it the client. Its callbacks count
// only while generation is the current one; 0 is never current.
func (a *acpExecution) dial(ctx context.Context, generation *atomic.Uint64) (*acpexec.Client, error) {
	command := a.b.opts.ACPCommand
	command.Executable = a.adapterExecutable()
	env := a.b.opts.Env
	if env == nil {
		env = os.Environ()
	}
	env = withAgentMode(append([]string{}, env...))
	if a.b.opts.CLI != "" {
		env = append(env, "CODEX_PATH="+a.b.opts.CLI)
	}
	if a.b.opts.Home != "" {
		env = append(env, "CODEX_HOME="+a.b.opts.Home)
	}
	current := func() bool {
		a.mu.Lock()
		defer a.mu.Unlock()
		g := generation.Load()
		return g != 0 && a.generation == g
	}
	c, err := acpexec.Start(ctx, acpexec.Options{Command: command, Dir: a.b.opts.Dir, Env: env,
		Version: a.b.opts.Version, MCP: a.b.opts.MCP, Stderr: os.Stderr}, acpexec.Handlers{
		Update: func(ctx context.Context, p acp.SessionNotification) error {
			if !current() {
				return nil
			}
			return a.update(ctx, p)
		},
		Subagent: func(ctx context.Context, p acpexec.SubagentNotification) error {
			if !current() {
				return nil
			}
			return a.subagent(ctx, p)
		},
		Notice: func(n acpexec.NoticeNotification) {
			if current() {
				acpexec.PublishNotice(n, a.b.sup.PublishNotice)
			}
		},
		Plan: func(_ context.Context, p providerprotocol.SessionPlanEvent) error {
			if !current() {
				return nil
			}
			return acpexec.PublishPlan(p, a.b.sup.Publish)
		},
		Compaction: func(_ context.Context, p providerprotocol.SessionCompactionEvent) error {
			if !current() {
				return nil
			}
			return acpexec.PublishCompaction(p, a.b.sup.Publish)
		},
		Permission: func(ctx context.Context, p acp.RequestPermissionRequest) (acp.RequestPermissionResponse, error) {
			if !current() {
				return acp.RequestPermissionResponse{Outcome: acp.NewRequestPermissionOutcomeCancelled()}, nil
			}
			return a.permission(ctx, p)
		},
		Elicitation: func(ctx context.Context, p acpexec.ElicitationRequest) (acp.CreateElicitationResponse, error) {
			if !current() {
				return acp.CreateElicitationResponse{Cancel: &acp.CreateElicitationCancel{}}, nil
			}
			return a.question(ctx, p)
		},
	})
	if err != nil {
		return nil, fmt.Errorf("codex ACP adapter unavailable; install @agentclientprotocol/codex-acp: %w", err)
	}
	if c.Info().AgentCapabilities.SessionCapabilities.Resume == nil {
		_ = c.Close()
		return nil, errors.New("codex ACP adapter does not support session resume")
	}
	return c, nil
}

// publish makes a dialed adapter the client.
func (a *acpExecution) publish(c *acpexec.Client, generation uint64, installed, adapter codexInstall) {
	a.mu.Lock()
	a.client, a.loaded = c, map[string]bool{}
	a.install, a.adapter = installed, adapter
	a.loading = map[string]bool{}
	a.children = map[string]acpChild{}
	a.proofQueues = map[string]*rootProofQueue{}
	a.configured = map[string]sessionConfig{}
	a.models, a.modelsAt = nil, time.Time{}
	close(a.childChanged)
	a.childChanged = make(chan struct{})
	a.mu.Unlock()
	go func() {
		<-c.Done()
		a.retireChildren(generation)
	}()
}

func (a *acpExecution) close() {
	a.startMu.Lock()
	defer a.startMu.Unlock()
	a.mu.Lock()
	c := a.client
	a.mu.Unlock()
	if c != nil {
		_ = c.Close()
	}
}

func (a *acpExecution) create(ctx context.Context, req platforms.CreateSessionRequest) (*platforms.CreateSessionResponse, error) {
	if err := absoluteACPDirectory(req.Directory); err != nil {
		return nil, errors.Join(platforms.ErrCreationRejected, providersupervisor.WithStatus(http.StatusBadRequest, err))
	}
	if err := a.checkConnectionProject(ctx, req.Directory); err != nil {
		return nil, errors.Join(platforms.ErrCreationRejected, err)
	}
	c, release, err := a.acquire(ctx, false)
	if err != nil {
		return nil, errors.Join(platforms.ErrCreationRejected, err)
	}
	defer release()
	resp, err := c.CreateSession(ctx, req.Directory, req.Creation)
	if err != nil {
		return nil, err // allocation may have happened; never replay
	}
	id := string(resp.SessionId)
	if id == "" {
		return nil, errors.New("codex ACP allocated an empty session ID")
	}
	a.mu.Lock()
	if a.client != c {
		a.mu.Unlock()
		return nil, errors.New("codex ACP exited after allocating session " + id)
	}
	a.loaded[id] = true
	a.fresh[id] = true
	a.mu.Unlock()
	a.b.mu.Lock()
	s := a.b.sessionLocked(id)
	s.dir, s.title = req.Directory, req.Title
	s.provider = "openai"
	a.b.mu.Unlock()
	return &platforms.CreateSessionResponse{ID: id}, nil
}

func creationCaller(creation *platforms.CreationIdentity) string {
	if creation == nil {
		return ""
	}
	return creation.SessionID
}

func (a *acpExecution) resume(ctx context.Context, c *acpexec.Client, id string) error {
	a.mu.Lock()
	child := false
	for _, entry := range a.children {
		child = child || entry.native == id
	}
	a.mu.Unlock()
	if child {
		return platforms.ErrUnsupported
	}
	a.b.mu.Lock()
	s := a.b.sessionLocked(id)
	a.b.mu.Unlock()
	s.loadMu.Lock()
	defer s.loadMu.Unlock()
	a.mu.Lock()
	if a.client != c {
		a.mu.Unlock()
		return errors.New("codex ACP connection changed before resume")
	}
	loaded := a.loaded[id]
	a.mu.Unlock()
	if loaded {
		a.b.mu.Lock()
		dir := s.dir
		a.b.mu.Unlock()
		return a.checkConnectionProject(ctx, dir)
	}
	native, _, err := a.b.conn(ctx)
	if err != nil {
		return err
	}
	thread, err := native.ReadThread(ctx, id, false)
	if err != nil {
		return notFound(err)
	}
	if thread.ID != id {
		return errors.New("codex history returned a different thread")
	}
	if thread.ParentThreadID != "" {
		return platforms.ErrUnsupported
	}
	if err := a.checkConnectionProject(ctx, thread.Cwd); err != nil {
		return err
	}
	if a.b.opts.ConnectionAccount && thread.ModelProvider != "" && thread.ModelProvider != "openai" {
		return fmt.Errorf("named Codex cannot resume a custom-provider session")
	}
	a.mu.Lock()
	a.loading[id] = true
	a.mu.Unlock()
	defer func() { a.mu.Lock(); delete(a.loading, id); a.mu.Unlock() }()
	_, err = c.ResumeSession(ctx, acp.ResumeSessionRequest{SessionId: acp.SessionId(id), Cwd: thread.Cwd})
	if err != nil {
		return threadLoadError(err) // ownership rejection never authorizes a native resume
	}
	a.b.mu.Lock()
	s = a.b.sessionLocked(id)
	s.dir, s.provider, s.model = thread.Cwd, thread.ModelProvider, thread.Model
	a.b.mu.Unlock()
	a.mu.Lock()
	if a.client != c {
		a.mu.Unlock()
		return errors.New("codex ACP connection changed during resume")
	}
	a.loaded[id] = true
	a.mu.Unlock()
	return nil
}

func absoluteACPDirectory(dir string) error {
	// Keep validation shared with platform creation without launching either
	// the adapter or native reader for malformed requests.
	if !filepath.IsAbs(dir) {
		return errors.New("directory must be absolute")
	}
	return nil
}

func (a *acpExecution) abort(ctx context.Context, id string) error {
	a.mu.Lock()
	c, target := a.client, ""
	if turn := a.turns[id]; turn != nil {
		turn.aborted = true
		target = id
	} else {
		for acpID, child := range a.children {
			if !child.running {
				continue
			}
			if child.native == id {
				target = acpID // the adapter knows a subagent only by its ACP ID
				break
			}
			if child.root == id {
				target = id // stops the subagents that outlived the root's turn
			}
		}
	}
	a.mu.Unlock()
	if c == nil || target == "" {
		return nil
	}
	return c.Cancel(ctx, acp.SessionId(target))
}

func (a *acpExecution) settle(id string, turn *acpTurn, err error, cancelled bool) {
	status := db.StatusDone
	if err != nil {
		a.b.errorMessage(id, err.Error())
		status = db.StatusError
	} else if turn.failed {
		status = db.StatusError
	} else if cancelled || turn.cancelled {
		status = db.StatusInterrupted
	}
	a.b.settle(id, status, turn.admission)
}
