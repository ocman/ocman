// Package sessionlifecycle owns conversation creation and direct session actions.
// Agent mutations stay in sessionsvc; owner and transport resolution stay in core.
package sessionlifecycle

import (
	"context"
	"database/sql"
	"net/http"
	"sync"
	"time"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/hostsvc"
	internalmcp "github.com/ocman/ocman/internal/mcp"
	"github.com/ocman/ocman/internal/module"
	"github.com/ocman/ocman/internal/platforms"
)

type Sessions interface {
	KnownPlatform(string) bool
	DirectoryCatalog(context.Context, string, platforms.DirectoryCatalogRequest) (*platforms.DirectoryCatalog, string, error)
	CooldownUntil(string) time.Time
	ResolvePlatformID(context.Context, string) (string, error)
	CreateConfigured(context.Context, string, platforms.CreateSessionRequest, []platforms.PermissionRule) (*platforms.CreateSessionResponse, error)
	ExecuteCommand(context.Context, string, platforms.ExecuteCommandRequest) error
	RunShell(context.Context, string, platforms.RunShellRequest) error
	Rename(context.Context, string, platforms.RenameSessionRequest) error
	Abort(context.Context, string, platforms.AbortRequest) error
	SetBackgroundLifecycle(context.Context, string, platforms.SetBackgroundLifecycleRequest) error
	Revert(context.Context, string, platforms.RevertSessionRequest) error
	Unrevert(context.Context, string, platforms.UnrevertSessionRequest) error
	Compact(context.Context, string, platforms.CompactRequest) error
	Fork(context.Context, string, platforms.ForkSessionRequest) (*platforms.CreateSessionResponse, error)
	Move(context.Context, string, platforms.MoveSessionRequest) error
	SetPermissionRules(context.Context, string, platforms.SetPermissionRulesRequest) error
}

// Deps reads mutable server options and adapters at call time. The direct-send
// callback is also used by the queue, without making queueing this module's job.
type Deps struct {
	DB                  *sql.DB
	Archive             func(context.Context, string, string, int64, bool) error
	ArchiveWatermark    func(context.Context, string, string) (int64, error)
	Enqueue             func(context.Context, string, platforms.SendMessageRequest) error
	DispatchQueued      func(context.Context, string, string)
	QueueList           http.HandlerFunc
	QueueDelete         http.HandlerFunc
	QueueMove           http.HandlerFunc
	Sessions            func() Sessions
	Owner               func(http.ResponseWriter, string, string) (hostsvc.Host, bool)
	CreatePlatform      func(context.Context, hostsvc.Host, string, string) (string, string, error)
	PermissionDefaults  func(context.Context, string, string) ([]platforms.PermissionRule, error)
	ProjectDefaultModel func(context.Context, string) string
	Projects            func(context.Context) ([]db.ProjectStats, error)
	InvestigationParent func(ctx context.Context, id, project string, caller *internalmcp.SessionCaller) (DraftParent, error)
	RecordDraftCreator  func(ctx context.Context, platform, id string, parent DraftParent) error
	Platforms           func() []platforms.Platform
	// PlatformKey names an adapter's registration, which tells accounts apart.
	PlatformKey func(platforms.Platform) string
	// ReadModels answers a directory's model list from the cache and calls
	// fetch when it has none or an old one. Nil reads the platform every time.
	// StoreModels is called before a live read; what it returns caches the
	// list that read found.
	ReadModels         func(ctx context.Context, platform, directory string, fetch func(context.Context) (*platforms.SessionModelsResponse, error)) (*platforms.SessionModelsResponse, error)
	StoreModels        func() func(ctx context.Context, platform, directory string, models *platforms.SessionModelsResponse)
	SendNow            func(context.Context, string, platforms.SendMessageRequest) error
	Broadcast          func(string, []byte)
	WithSessionAdapter func(http.ResponseWriter, *http.Request, func(http.ResponseWriter, *http.Request, string, platforms.Platform))
	Privileged         func(*http.Request) bool
	Router             func() *hostsvc.Router
	UploadReadTimeout  func() time.Duration
}

type Module struct {
	d                 Deps
	workers           module.Workers
	launchSlots       chan struct{}
	draftOutcomeLocks [64]sync.Mutex
}

func NewModule(d Deps) *Module { return &Module{d: d, launchSlots: make(chan struct{}, 4)} }
func (*Module) Name() string   { return "sessionlifecycle" }

func (m *Module) Routes(r module.Router) {
	m.draftRoutes(r)
	r.Local("POST /api/sessions/one-off", m.HandleOneOffDirectory)
	r.Local("POST /api/sessions/prepare", m.HandlePrepareSession)
	r.Local("POST /api/sessions/plan-clone", m.HandlePlanProjectClone)
	r.Local("POST /api/sessions/start", m.HandleStartSession)
	for _, route := range []struct {
		pattern string
		handler http.HandlerFunc
	}{
		{"POST /api/session/{id}/attachment", m.HandleSessionAttachment},
		{"POST /api/session/{id}/restart-opencode", m.HandleSessionRestartOpencode},
		{"POST /api/session/{id}/reload-opencode", m.HandleSessionReloadOpencode},
		{"POST /api/session/{id}/command", m.HandleSessionCommand},
		{"POST /api/session/{id}/shell", m.HandleSessionShell},
		{"POST /api/session/{id}/abort", m.HandleSessionAbort},
		{"POST /api/session/{id}/background/{taskID}/stop", m.HandleBackgroundTaskStop},
		{"GET /api/session/{id}/background", m.HandleBackgroundTasks},
		{"PUT /api/session/{id}/background/{taskID}/lifecycle", m.HandleBackgroundLifecycle},
		{"POST /api/session/{id}/revert", m.HandleSessionRevert},
		{"POST /api/session/{id}/unrevert", m.HandleSessionUnrevert},
		{"POST /api/session/{id}/compact", m.HandleSessionCompact},
		{"POST /api/session/{id}/fork", m.HandleSessionFork},
		{"POST /api/session/{id}/move", m.HandleSessionMove},
		{"PATCH /api/session/{id}", m.HandleSessionRename},
		{"GET /api/session/{id}/permission-rules", m.HandleSessionPermissionRulesGet},
		{"PUT /api/session/{id}/permission-rules", m.HandleSessionPermissionRulesSet},
		{"PUT /api/session/{id}/native-permission-mode", m.HandleNativePermissionModeSet},
	} {
		r.Handle(route.pattern, route.handler)
	}
}
