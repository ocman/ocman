package autoapprove

import (
	"context"
	"net/http"
	"sync"

	"github.com/ocman/ocman/internal/module"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/state"
)

// ModuleDeps is what the composition root supplies to the auto-approve
// module. The session-scoped permission paths (SSE tee, notify, replies)
// stay server infrastructure and reach the pipeline through Service.
type ModuleDeps struct {
	// Engine wires the pipeline itself, including its Store; the server
	// leaves Store nil without a state DB.
	Engine Deps
	// Store backs the settings and per-session routes. May be nil.
	Store *state.DB
	// Session resolves the adapter owning a request's session, writing the
	// error response itself when there is none.
	Session func(w http.ResponseWriter, r *http.Request, sessionID string) platforms.Platform
	// DefaultEnabled supplies the startup fallback when no setting was saved.
	DefaultEnabled func() bool
	// ModelOptions lists selectable judge models; nil asks the running
	// OpenCode instances.
	ModelOptions func(context.Context) []string
	ModelEntries func(context.Context) []platforms.SessionModel
	// OpenCode reports whether this machine runs OpenCode; without it the
	// headless watcher and model discovery stay off. Nil means enabled.
	OpenCode func() bool
	// Watchers supplies owner-local account scopes. Nil preserves legacy wiring.
	Watchers func() []WatcherConfig
}

// Module owns the auto-approve routes, the judge settings, the judge delay
// seed and the headless watcher's lifetime.
type Module struct {
	ModuleDeps
	svc *Service
}

var (
	_ module.Module  = (*Module)(nil)
	_ module.Starter = (*Module)(nil)
	_ module.Runner  = (*Module)(nil)
)

func NewModule(deps ModuleDeps) *Module {
	svc := NewService(deps.Engine)
	if deps.ModelOptions == nil {
		deps.ModelOptions = svc.runningModelOptions
	}
	return &Module{ModuleDeps: deps, svc: svc}
}

func (m *Module) Name() string { return "autoapprove" }

// Service is the pipeline the server's permission paths drive.
func (m *Module) Service() *Service { return m.svc }

// Routes are more specific than the server's /api/session/ dispatcher, so
// the mux sends the session routes here.
func (m *Module) Routes(r module.Router) {
	r.Handle("GET /api/session/{id}/auto-approve", m.withSession(m.handleAutoApproveGet))
	r.Handle("POST /api/session/{id}/auto-approve", m.withSession(m.handleAutoApproveSet))
	r.Handle("GET /api/session/{id}/approved-permissions", m.withSession(m.handleApprovedPermissions))
	r.Handle("GET /api/session/{id}/permission-policy", m.withSession(m.handleManualPolicy))
	r.Handle("PUT /api/session/{id}/permission-policy", m.withSession(m.handleManualPolicy))
	r.Setting("/api/settings/auto-approve", m.handleAutoApproveDefault)
	r.Setting("/api/settings/prompt-sections", m.handlePromptSections)
	r.Setting("/api/settings/judge-delay", m.handleJudgeDelay)
	r.Setting("/api/settings/judge-model", m.handleJudgeModel)
	r.LocalSetting("/api/settings/judge-endpoint", m.handleJudgeEndpoint)
	r.Handle("GET /api/settings/judge-model/options", m.handleJudgeModelOptions)
}

// Start seeds the cached judge delay so the first permission event has it
// without a database round-trip.
func (m *Module) Start(ctx context.Context) error {
	delay := int64(state.DefaultJudgeDelayMs)
	if m.Store != nil {
		if d, err := m.Store.GetJudgeDelayMs(ctx); err == nil {
			delay = d
		}
	}
	m.svc.SetJudgeDelayMs(delay)
	m.svc.Bind(ctx)
	return nil
}

// Run is the headless watcher: it subscribes to every OpenCode instance's
// event stream so permission prompts are judged with no browser open.
// It then joins the background judges.
func (m *Module) Run(ctx context.Context) {
	if m.Watchers != nil {
		var workers sync.WaitGroup
		for _, config := range m.Watchers() {
			workers.Go(func() { m.svc.runConnectionWatcher(ctx, config) })
		}
		workers.Wait()
	} else if m.openCode() {
		m.svc.RunWatcher(ctx)
	}
	<-ctx.Done()
	m.svc.Shutdown()
}

func (m *Module) openCode() bool { return m.OpenCode == nil || m.OpenCode() }

// runningModelOptions lists every "provider/model" OpenCode knows about,
// asking whichever running instance answers first. Any instance will do:
// the provider catalog is a property of the user's OpenCode config, not of
// the directory the instance serves.
func (s *Service) runningModelOptions(ctx context.Context) []string {
	if reader, ok := s.OpencodeAdapter().(platforms.ModelOptionsReader); ok {
		return reader.ModelOptions(ctx)
	}
	return nil
}
