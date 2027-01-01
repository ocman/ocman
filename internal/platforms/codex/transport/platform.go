package codextransport

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"

	log "github.com/sirupsen/logrus"

	"github.com/ocman/ocman/internal/hostsvc"
	"github.com/ocman/ocman/internal/hostsvc/local"
	"github.com/ocman/ocman/internal/ocruntime"
	"github.com/ocman/ocman/internal/platformconnections"
	"github.com/ocman/ocman/internal/platforms"
	acpexec "github.com/ocman/ocman/internal/platforms/acp"
	codexprovider "github.com/ocman/ocman/internal/platforms/codex/provider"
	"github.com/ocman/ocman/internal/platforms/provider"
	"github.com/ocman/ocman/internal/state"
	"github.com/ocman/ocman/internal/tmux"
)

// supervisorIdentity is part of the launch identity: a supervisor launched
// with another CLI or an older backend is drained and replaced.
// mcp-token/v1: supervisors from before the MCP bearer token drain and are
// replaced, so no session keeps connecting without it.
// cli-upgrade/v1: supervisors that cannot notice a replaced Codex CLI drain too.
// ask-ocman/v1: older ones let Codex's own reviewer answer approvals.
// mcp-approval-names/v1: older ones ask without naming the MCP tool, so rules
// that allow only one tool reject it.
// acp-2.18/v1: older ones match rules against the shell wrapper that newer
// adapters send, and cannot read quota.
// A supervisor from an earlier ocman build is replaced once idle; add an entry
// here only when a busy one must stop taking turns until it is replaced.
const supervisorIdentity = "codex-supervisor/acp-v1-subagents/mcp-token-v1/command-catalog-v1/project-layers-v1/native-work-v1/prompt-suggestions-v1/cli-upgrade-v1/ask-ocman-v1/mcp-approval-names-v1/acp-2.18-v1"

type costCalculator interface {
	CalcCost(string, int64, int64, int64, int64) float64
}

// Config is what New needs from the application.
type Config struct {
	Skills  map[string][]byte
	State   *state.DB
	DataDir string
	Pricing costCalculator
	Version string // ocman's version, reported to Codex as its client
	// Connection pins a named account. Nil preserves the legacy machine account.
	Connection *ConnectionConfig
	// WaitForMCP holds launches and recovery until the server publishes the
	// final listener outcome through SetMCPAddr.
	WaitForMCP bool
}

// New composes the Codex platform. Nothing is launched here: the supervisor
// starts on the first session operation, and one that survived an earlier
// dashboard is reattached in the background.
func New(ctx context.Context, cfg Config) platforms.Integration {
	p, err := newPlatform(ctx, cfg, launcher{})
	if err != nil {
		log.WithError(err).Warn("Codex sessions unavailable")
		return nil // a typed nil would register a broken platform
	}
	return p
}

// launcher resolves the processes the platform starts; tests replace it.
type launcher struct {
	exe string // ocman, launched as `ocman provider codex`
	cli string // codex
	acp string // installed codex-acp adapter
}

func newPlatform(ctx context.Context, cfg Config, l launcher) (*Platform, error) {
	if l.exe == "" {
		exe, err := os.Executable()
		if err != nil {
			return nil, err
		}
		l.exe = exe
	}
	if l.cli == "" {
		l.cli = "codex"
		if path, err := exec.LookPath(l.cli); err == nil {
			l.cli = path
		}
	}
	if l.acp == "" {
		l.acp = "codex-acp"
		if path, err := exec.LookPath(l.acp); err == nil {
			l.acp = path
		}
	}
	paths, err := resolvePlatformPaths(ctx, cfg)
	if err != nil {
		return nil, err
	}
	if err := acpexec.SyncSkills(paths.home, cfg.Skills); err != nil {
		log.WithError(err).Warn("installing Codex skills")
	}
	var rules *provider.Rules
	rules, err = provider.OpenRules(filepath.Join(paths.data, "codex-rules.json"))
	if err != nil {
		return nil, fmt.Errorf("permission rules unreadable: %w", err) // never start without the saved denies
	}
	ctx, stop := context.WithCancel(ctx)
	p := &Platform{
		ctx: ctx, stop: stop, cli: l.cli, acpCLI: l.acp, root: paths.root, home: paths.home,
		pricing: cfg.Pricing,
		history: newHistory(l.cli, cfg.Version, paths.home, paths.named),
		slot:    provider.SupervisorSlot{Rules: rules, LogPrefix: "codex", ClosedErr: errors.New("codex platform closed")},
		mcp:     new(provider.MCPGate),
	}
	if cfg.WaitForMCP {
		p.mcp = provider.NewMCPGate()
	}
	// Keep sockets short. Their per-instance names include the scoped root hash;
	// MCP authentication still belongs to this owner, not a named account.
	runtime := ocruntime.NewBackendRuntime(codexprovider.PlatformID, l.exe, filepath.Join(cfg.DataDir, "p"))
	runtime.Args = func() []string {
		args := []string{"--codex-cli", l.cli, "--codex-acp-cli", l.acp, "--codex-home", paths.home, "--ocman-version", cfg.Version}
		if paths.named {
			args = append(args, "--connection-account")
		}
		return append(args, acpexec.OwnerArgs(p.mcp.Addr(), cfg.DataDir)...)
	}
	runtime.Identity = func() string {
		return paths.runtimeIdentity(strings.Join([]string{l.cli, l.acp, paths.home, supervisorIdentity, p.mcp.Addr()}, "\x00"))
	}
	var runtimeState local.ProviderState
	if cfg.State != nil {
		runtimeState = cfg.State
	}
	if paths.named {
		if cfg.State == nil {
			stop()
			return nil, fmt.Errorf("named Codex requires owner state")
		}
		connection, err := platformconnections.New(cfg.State).Get(ctx, cfg.Connection.ID)
		if err != nil {
			stop()
			return nil, err
		}
		if connection.Kind != "codex" || connection.Directory != paths.home {
			stop()
			return nil, fmt.Errorf("named Codex persisted home differs from selected home")
		}
		runtimeState, err = platformconnections.NewRuntimeStore(ctx, cfg.State, connection)
		if err != nil {
			stop()
			return nil, err
		}
	}
	p.slot.Successor = func(ctx context.Context) (*provider.Adapter, error) {
		_, a, err := p.ensure(ctx)
		return a, err
	}
	p.mgr = &local.ProviderManager{Runtime: runtime, State: runtimeState, OnDrain: p.onDrain, CanonicalRoots: paths.named}
	if cfg.State != nil {
		p.slot.Go(p.recover)
	}
	return p, nil
}

// Platform is the Codex integration: the current supervisor's adapter,
// replaced when the supervisor is relaunched, plus the history source.
type Platform struct {
	ctx     context.Context
	stop    context.CancelFunc
	cli     string
	acpCLI  string
	root    string
	home    string
	mgr     *local.ProviderManager
	history *history
	pricing costCalculator
	mcp     *provider.MCPGate
	mcpMu   sync.Mutex // fences SetMCPAddr's recovery against Close

	ensureMu sync.Mutex // one launch at a time
	slot     provider.SupervisorSlot
}

func (*Platform) ID() platforms.ID { return codexprovider.PlatformID }

func (*Platform) DisplayName() string { return platforms.DisplayName(codexprovider.PlatformID) }

// Capabilities are the supervisor's, known before one runs.
func (*Platform) Capabilities() platforms.Capabilities {
	caps := codexprovider.Capabilities().Capabilities
	// ACP abort targets the session, not a particular turn. A replacement
	// turn could otherwise be stopped after the user confirmed its predecessor.
	caps.Handoff = platforms.TextHandoff(false, 96000)
	caps.ExactPatterns = true
	caps.LiveConnectionHint = "Install codex, codex-acp and tmux on this machine, then sign in with codex login."
	return caps
}

// Available reports a usable Codex: the CLI and tmux to host its supervisor.
func (p *Platform) Available(context.Context) bool { return p.RuntimeAvailable() }

func (p *Platform) RuntimeAvailable() bool {
	_, err := exec.LookPath(p.cli)
	_, acpErr := exec.LookPath(p.acpCLI)
	return err == nil && acpErr == nil && tmux.IsAvailable()
}

// SetMCPAddr replaces a surviving supervisor safely if its listener changed.
func (p *Platform) SetMCPAddr(addr string) {
	p.mcpMu.Lock()
	defer p.mcpMu.Unlock()
	_, _, _, closed := p.slot.State()
	if closed {
		return
	}
	// The first publication releases the recovery that New started.
	if p.mcp.Publish(addr) && p.mgr.State != nil {
		p.slot.Go(p.recover)
	}
}

// EnsureRuntime starts the machine-wide supervisor; every directory shares it.
func (p *Platform) EnsureRuntime(ctx context.Context, dir string) (*hostsvc.EnsureRuntimeResult, error) {
	if !filepath.IsAbs(dir) {
		return nil, fmt.Errorf("codex directory must be absolute: %q", dir)
	}
	res, _, err := p.ensure(ctx)
	if err != nil {
		return nil, err
	}
	out := *res
	out.RepoRoot = dir
	return &out, nil
}

func (p *Platform) recover() {
	if p.mcp.Wait(p.ctx, p.ctx) != nil {
		return
	}
	ctx := p.ctx // pending approvals may take longer than a request timeout
	err := p.mgr.UntilCurrent(ctx, p.root, func() (*hostsvc.EnsureRuntimeResult, bool, error) {
		p.ensureMu.Lock()
		defer p.ensureMu.Unlock()
		res, ok, err := p.mgr.Recover(ctx, p.root)
		if err == nil && ok {
			_, err = p.attach(ctx, res.Endpoint)
		}
		return res, ok, err
	})
	if err != nil {
		log.WithError(err).Warn("codex: reattaching the supervisor")
	}
}

// ensure launches or re-probes the supervisor and attaches to it.
func (p *Platform) ensure(ctx context.Context) (*hostsvc.EnsureRuntimeResult, *provider.Adapter, error) {
	if err := p.mcp.Wait(ctx, p.ctx); err != nil {
		return nil, nil, err
	}
	p.ensureMu.Lock()
	defer p.ensureMu.Unlock()
	res, err := p.mgr.Ensure(ctx, p.root)
	if err != nil {
		return nil, nil, err
	}
	a, err := p.attach(ctx, res.Endpoint)
	return res, a, err
}

// attach connects to the supervisor at endpoint, replacing the adapter of
// an earlier one. A new adapter starts with empty caches (the replacement's
// sequence restarts) and gets the rules, sink, handler and headless stream.
func (p *Platform) attach(ctx context.Context, endpoint string) (*provider.Adapter, error) {
	return p.slot.Attach(ctx, endpoint, false, true)
}

// current is the attached adapter, nil before the supervisor first runs.
func (p *Platform) current() *provider.Adapter { return p.slot.Current() }

// do runs fn on the supervisor, launching it when none is attached. A call
// that could not reach the supervisor relaunches one that has gone away, so
// the next call works. Only a refused dial, which never delivered the
// request, is retried: a request lost on an open connection may have started
// a turn before the supervisor died.
func (p *Platform) do(ctx context.Context, fn func(*provider.Adapter) error) error {
	a, endpoint, draining, _ := p.slot.State()
	inst := &ocruntime.Instance{ID: filepath.Base(filepath.Dir(strings.TrimPrefix(endpoint, "unix://")))}
	current := p.mgr.Runtime.Current(inst) && !p.mgr.Runtime.StaleEndpoint(endpoint)
	if draining {
		return platforms.ErrBusy
	}
	if a == nil || !current {
		var err error
		if _, a, err = p.ensure(ctx); err != nil {
			return err
		}
	}
	err := fn(a)
	if !errors.Is(err, platforms.ErrPlatformUnreachable) {
		return err
	}
	_, next, ensureErr := p.ensure(ctx)
	if ensureErr != nil || !undelivered(err) {
		return err
	}
	return fn(next)
}

// onDrain attaches before the manager waits for active turns and prompts.
// A version-skewed supervisor exposes only version-independent routes.
func (p *Platform) onDrain(_, endpoint string, compatible bool) {
	if _, err := p.slot.Attach(p.ctx, endpoint, true, compatible); err != nil {
		log.WithError(err).Warn("codex: attaching a draining supervisor")
	}
}

// reply must not wait for replacement: the manager may be waiting for this
// very prompt to settle before it can finish draining.
func (p *Platform) reply(ctx context.Context, fn func(*provider.Adapter) error) error {
	if a := p.current(); a != nil {
		return fn(a)
	}
	return p.do(ctx, fn)
}

// undelivered reports a request that never reached a supervisor.
func undelivered(err error) bool {
	var op *net.OpError
	return errors.Is(err, platforms.ErrPlatformUnreachable) && errors.As(err, &op) && op.Op == "dial"
}

// Close stops the event streams and history reader; the supervisor keeps
// running for the next dashboard (AD-4).
func (p *Platform) Close() {
	p.mcpMu.Lock()
	a, _ := p.slot.BeginClose()
	p.mcpMu.Unlock()
	p.stop()
	p.slot.Wait()
	if a != nil {
		a.Close()
	}
	p.history.close()
}
