// Package autoapprove implements ocman's LLM-judged permission
// auto-approval pipeline: an SSE tee that observes permission.asked
// events, a per-permission state machine with dedup and cancellation,
// a transient-session LLM judge, a per-session safe-permission cache, and
// a headless watcher that subscribes to every running OpenCode
// instance's /global/event stream.
//
// Module (module.go) is the feature module: it owns the auto-approve and
// judge-settings routes, seeds the judge delay at startup and runs the
// headless watcher. The server's session paths (SSE tee, notify, permission
// replies) drive the pipeline through Service, whose external dependencies
// are injected via Deps.
package autoapprove

import (
	"context"
	"errors"
	"io"
	"sync"
	"sync/atomic"

	"github.com/ocman/ocman/internal/db"

	"github.com/ocman/ocman/internal/module"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/platforms/opencode/api"
	"github.com/ocman/ocman/internal/state"
)

// errNoSessionDirResolver is returned by ResolveSessionDir when no
// SessionDir dependency is wired, so the judge falls through to human
// review rather than proceeding without a directory.
var errNoSessionDirResolver = errors.New("no session directory resolver")

// SettingsStore is the slice of *state.DB the pipeline needs. Nil is
// allowed everywhere it is consulted (settings fall back to defaults
// and approvals simply aren't persisted).
type SettingsStore interface {
	GetAutoApprove(context.Context, string, string) (enabled bool, exists bool, err error)
	GetJudgeDelayMs(context.Context) (int64, error)
	GetPromptSections(context.Context) ([]state.PromptSection, error)
	GetSetting(context.Context, string) (value string, ok bool, err error)
	RecordApprovedPermission(context.Context, string, string, state.ApprovedPermission) error
	UpsertPermissionLifecycle(context.Context, state.PermissionLifecycle) error
}

type CommitStore interface {
	RecordSessionCommit(context.Context, state.SessionCommit) (bool, error)
}

// Deps bundles the service's external dependencies. Every func field
// is optional — nil fields turn the corresponding side effect into a
// no-op, which is what the tests rely on.
type Deps struct {
	// OpenCodeAuth authenticates judge and headless watcher traffic.
	OpenCodeAuth ocapi.Auth

	// SelectJudge chooses a backend per permission. A nil result leaves the
	// prompt for the user. When unset, use a discovered OpenCode instance.
	SelectJudge func(platformID platforms.ID, directory string) Judge
	// FallbackJudge decides when SelectJudge is unset and no OpenCode
	// instance is reachable for the directory (AD-8's Claude judge). May be nil.
	FallbackJudge Judge
	// OpenCodeDisabled keeps the OpenCode judge and its port discovery
	// (`opencode --version`, lsof) out of a Claude-only ocman (FR-1/AD-1).
	OpenCodeDisabled bool

	// Store persists/loads settings and approval audit rows. May be nil.
	Store SettingsStore
	// CommitStore persists live terminal observations independently of judge
	// enablement. It is normally the same state DB as Store.
	CommitStore CommitStore
	// RecordTypeSafeUsage persists hosted reviewer token counts, never credentials.
	RecordTypeSafeUsage func(context.Context, string, *int64, *int64) error

	// SessionDir resolves a session ID to its working directory (used
	// for OpenCode port discovery). May be nil when no session DB is
	// available; the judge then falls through to human review.
	SessionDir func(sessionID string) (string, error)
	// RecentUserMessages reads ingested owner-local prose, never native history.
	RecentUserMessages func(context.Context, platforms.ID, string) ([]string, error)
	// JudgeUserMessages returns fresh user prose with explicit windowing metadata.
	JudgeUserMessages func(context.Context, platforms.ID, string) (JudgeUserContext, error)

	// ParentSessionID resolves a (possibly child) session ID to its
	// parent session ID, returning ok=false when the session is not a
	// tracked child (or no resolver is wired). Used so a child session
	// inherits the parent's safe-command cache: a command the parent
	// already had auto-approved is approved for the child without a
	// fresh judge run or a user prompt. May be nil.
	ParentSessionID  func(context.Context, string) (parentID string, ok bool)
	PermissionParent func(context.Context, platforms.Platform, string) (string, error)

	// OpencodePlatform resolves the OpenCode platform adapter for the
	// headless watcher. May be nil / return nil; Ensure fails safe.
	OpencodePlatform func() platforms.Platform
	ReviewerPlatform func() platforms.Platform // judge account only; never changes the watched session's owner

	// PermissionAsked records every prompt, independently of judge enablement.
	PermissionAsked func(state.InboxPermission)

	// PromptNeedsUser reports that a prompt has been left for the user to
	// answer, with kind "permission" or "question". It is deliberately
	// downstream of the auto-approval decision rather than on the raw
	// permission.asked edge: a permission the judge approves is never the
	// user's problem, so reporting on ask would page the user for work that
	// resolves itself a second later. It carries identity only — no
	// permission text, patterns or metadata — so a consumer that forwards it
	// off-box cannot leak the command being requested. May be nil.
	PromptNeedsUser func(platformID, sessionID, kind, requestID string)

	// Broadcast hooks fan events out to every connected client. All
	// optional. The resolved hooks carry the platform that owns the
	// prompt, like BroadcastSessionIdle.
	BroadcastPermissionResolved func(platformID, sessionID, permissionID, reason string)
	BroadcastQuestionResolved   func(platformID, sessionID, requestID, reason string)
	// BroadcastSessionIdle carries the platform the edge came from: a
	// session's identity is (platform, sessionID), and the consumer drains
	// that session's message queue with it.
	BroadcastSessionIdle func(platformID, sessionID string)
	RecordTurnFailure    func(context.Context, string, []byte)
	// BroadcastQueueChanged pushes a session's follow-up queue to clients
	// after the platform's own queue changed. Optional.
	BroadcastQueueChanged   func(platformID, sessionID string)
	BroadcastSessionChanged func(sessionID string)
	BroadcastSessionStatus  func(sessionID string, status db.SessionStatus)
	BroadcastSessionTitle   func(sessionID, title string)
	BroadcastGlobalEvent    func(event string, data []byte)
	BroadcastGitCommand     func(sessionID, action string)
	// SessionRetry fires on every retry status; the consumer decides
	// whether it is a quota wall.
	SessionRetry func(sessionID string, status SessionStatus)
	// RefreshSession updates the list snapshot before a first-sighting
	// broadcast. Nil keeps the full-invalidation fallback.
	RefreshSession func(context.Context, string) error

	// DefaultEnabled is the server-wide auto-approve default applied
	// when a session has no per-session override.
	DefaultEnabled bool
	// DefaultEnabledFunc, when set, replaces DefaultEnabled and is read per
	// prompt, so a managed remote follows its hub's default.
	DefaultEnabledFunc func() bool
}

func (s *Service) defaultEnabled() bool {
	if s.deps.DefaultEnabledFunc != nil {
		return s.deps.DefaultEnabledFunc()
	}
	return s.deps.DefaultEnabled
}

// ObservePermissionPrompt retains the full action scope, including OpenCode's
// distinct "always" patterns, without depending on whether the judge runs.
func (s *Service) ObservePermissionPrompt(platformID platforms.ID, sessionID string, prompt platforms.LivePrompt) {
	if s == nil || s.deps.PermissionAsked == nil {
		return
	}
	if id, _ := prompt["sessionID"].(string); id != "" {
		sessionID = id
	}
	permissionID, _ := prompt["id"].(string)
	permission, _ := prompt["permission"].(string)
	metadata, _ := prompt["metadata"].(map[string]any)
	s.deps.PermissionAsked(state.InboxPermission{Platform: string(platformID), SessionID: sessionID, PermissionID: permissionID, Permission: permission, Patterns: prompt.StringsField("patterns"), Always: prompt.StringsField("always"), Metadata: metadata})
}

// promptNeedsUser reports a prompt the user has to answer. Nil-safe, and safe
// to call more than once for the same prompt: consumers key on the request ID.
func (s *Service) promptNeedsUser(platformID platforms.ID, sessionID, kind, requestID string) {
	if s == nil || s.deps.PromptNeedsUser == nil || sessionID == "" || requestID == "" {
		return
	}
	s.deps.PromptNeedsUser(string(platformID), sessionID, kind, requestID)
}

// ObserveQuestionPrompt reports a question as needing the user. Unlike a
// permission, a question is never auto-answered, so asking it is already the
// decision that it is the user's to answer.
func (s *Service) ObserveQuestionPrompt(platformID platforms.ID, prompt platforms.LivePrompt) {
	sessionID, _ := prompt["sessionID"].(string)
	requestID, _ := prompt["id"].(string)
	s.promptNeedsUser(platformID, sessionID, "question", requestID)
}

// Service owns the auto-approve pipeline state for the lifetime of the
// ocman process. The zero value is usable in tests; production code
// uses NewService so the judge is wired against real port discovery.
type Service struct {
	deps          Deps
	manualRulesMu sync.RWMutex

	// judge is the default OpenCode backend and owns its model settings.
	judge *PermissionJudge

	// judgeDelayMs is the cached value of the judge delay setting.
	// Seeded at startup and updated whenever the setting is changed via
	// the API — written from an HTTP handler and read from the watcher
	// and SSE tee goroutines, hence atomic.
	judgeDelayMs atomic.Int64

	// sseSessions maps sessionID -> every live SSE writer for connected
	// clients. See RegisterSink.
	sseSessions   map[string]map[*Sink]struct{}
	sseSessionsMu sync.Mutex

	// life bounds every background judge; Shutdown cancels it, refuses new
	// ones and joins the running ones (jobs).
	lifeMu  sync.Mutex
	life    context.Context
	stop    context.CancelFunc
	stopped bool
	jobs    sync.WaitGroup
	// audits runs the audit writes Shutdown joins after the judges.
	audits module.Workers

	// autoApprove tracks the per-permission state of the pipeline.
	// Keyed by "sessionID|permissionID". See autoApproveStatus.
	autoApprove   map[string]*autoApproveStatus
	autoApproveMu sync.Mutex

	// safeCommandCache remembers exact safe requests per session.
	safeCommandCache   map[string]map[string]string
	safeCommandCacheMu sync.Mutex

	// askedCache remembers the immutable permission snapshot from a
	// permission.asked event, keyed by "sessionID|permissionID", so a
	// later permission.replied can be persisted with the original text,
	// patterns, metadata, and first-observed timestamp. Bounded
	// (see askedCacheMax) and evicted on reply. See HandlePermissionReplied.
	askedCache   map[string]askedPermission
	askedCacheMu sync.Mutex
}

// NewService returns a Service wired against the real OpenCode port
// discovery.
func NewService(deps Deps) *Service {
	judge := newPermissionJudge(deps.OpenCodeAuth)
	judge.store = deps.Store
	judge.recordUsage = deps.RecordTypeSafeUsage
	svc := &Service{
		deps:             deps,
		judge:            judge,
		sseSessions:      make(map[string]map[*Sink]struct{}),
		autoApprove:      make(map[string]*autoApproveStatus),
		safeCommandCache: make(map[string]map[string]string),
		askedCache:       make(map[string]askedPermission),
	}
	if !deps.OpenCodeDisabled || deps.ReviewerPlatform != nil {
		judge.openCodePort = svc.reviewerPort
	}
	judge.sessionIdentity = svc.judgeSessionIdentity
	if deps.ReviewerPlatform != nil {
		judge.accountClient = svc.reviewerHTTPClient
		judge.reviewerRun = svc.snapshotReviewer
	}
	return svc
}

// openCodeDiscovery is the wired OpenCode adapter's port discovery, or nil
// when no OpenCode adapter is registered.
func (s *Service) openCodeDiscovery() platforms.InstancePorts {
	if a, ok := s.OpencodeAdapter().(platforms.InstancePortProvider); ok {
		return a.InstancePorts()
	}
	return nil
}

// discoverOpenCodePorts lists the running instances (directory -> port).
func (s *Service) discoverOpenCodePorts() map[string]string {
	if d := s.openCodeDiscovery(); d != nil {
		return d.DiscoverOpenCodePorts()
	}
	return map[string]string{}
}

// openCodePort resolves the instance serving directory, or "".
func (s *Service) openCodePort(directory string) string {
	if d := s.openCodeDiscovery(); d != nil {
		return d.DiscoverOpenCodePort(directory)
	}
	return ""
}

// ResolveSessionDir resolves a session ID to its working directory via
// the injected SessionDir dependency. Returns an error when no
// resolver is wired (so the judge falls through to human review). Kept
// exported so the server-side adapter wiring can be tested end-to-end.
func (s *Service) ResolveSessionDir(sessionID string) (string, error) {
	if s == nil || s.deps.SessionDir == nil {
		return "", errNoSessionDirResolver
	}
	return s.deps.SessionDir(sessionID)
}

// ResolveParentSessionID resolves a (possibly child) session ID to its
// parent via the injected ParentSessionID dependency, returning
// ok=false when the session is not a tracked child or no resolver is
// wired. Kept exported so the server-side closure wiring can be tested
// end-to-end (mirrors ResolveSessionDir).
func (s *Service) ResolveParentSessionID(ctx context.Context, childID string) (string, bool) {
	if s == nil || s.deps.ParentSessionID == nil {
		return "", false
	}
	return s.deps.ParentSessionID(ctx, childID)
}

// OpencodeAdapter returns the OpenCode platform adapter via the
// injected OpencodePlatform dependency, or nil when none is wired.
func (s *Service) OpencodeAdapter() platforms.Platform {
	if s == nil || s.deps.OpencodePlatform == nil {
		return nil
	}
	return s.deps.OpencodePlatform()
}

// JudgeDelayMs returns the cached judge delay.
func (s *Service) JudgeDelayMs() int64 { return s.judgeDelayMs.Load() }

// SetJudgeDelayMs updates the cached judge delay (called at startup
// seeding and whenever the setting changes via the API).
func (s *Service) SetJudgeDelayMs(ms int64) { s.judgeDelayMs.Store(ms) }

// JudgeModel returns the judge's current model selection. Empty when
// the service has no judge. Used by the settings handler tests to
// assert ReloadJudgeModel applied a change.
func (s *Service) JudgeModel() (provider, modelID string) {
	if s == nil || s.judge == nil {
		return "", ""
	}
	return s.judge.model()
}

// ReloadJudgeModel re-reads the persisted judge model setting and
// applies it to the judge, falling back to the built-in default when
// the setting is unset or malformed. No-op when the service has no
// judge.
func (s *Service) ReloadJudgeModel(ctx context.Context) {
	if s == nil || s.judge == nil {
		return
	}
	if provider, modelID, ok := loadJudgeModel(ctx, s.deps.Store); ok {
		s.judge.setModel(provider, modelID)
	} else {
		s.judge.setModel(judgeModelProvider, judgeModelID)
	}
}

// broadcastPermissionResolved invokes the injected hook, if any.
func (s *Service) broadcastPermissionResolved(platformID platforms.ID, sessionID, permissionID, reason string) {
	if s.deps.BroadcastPermissionResolved != nil {
		s.deps.BroadcastPermissionResolved(string(platformID), sessionID, permissionID, reason)
	}
}

// broadcastQuestionResolved invokes the injected hook, if any.
func (s *Service) broadcastQuestionResolved(platformID platforms.ID, sessionID, requestID, reason string) {
	if s.deps.BroadcastQuestionResolved != nil {
		s.deps.BroadcastQuestionResolved(string(platformID), sessionID, requestID, reason)
	}
}

// broadcastGlobalEvent invokes the injected hook, if any.
func (s *Service) broadcastGlobalEvent(event string, data []byte) {
	if s.deps.BroadcastGlobalEvent != nil {
		s.deps.BroadcastGlobalEvent(event, data)
	}
}

// Sink wraps an SSE response writer with the synchronisation needed
// to safely emit events from background goroutines.
//
// The auto-approve pipeline emits events long after the triggering
// permission.asked has been processed (after the configured delay +
// judge execution). The originating SSE connection may have closed in
// the meantime; without coordination, writes to the underlying
// http.ResponseWriter would panic the moment Go's connection
// bookkeeping recycles the bufio.Writer.
//
// close() sets closed=true under mu so any concurrent write either
// completes against the live writer or sees closed=true and skips. All
// writes go through write(), which takes the same mutex.
type Sink struct {
	w            io.Writer
	flush        func()
	mu           sync.Mutex
	closed       bool
	asyncMu      sync.Mutex
	asyncRunning bool
	pendingEvent string
	pendingData  []byte
	queueMu      sync.Mutex
	queue        []queuedEvent
	queueRunning bool
}

type queuedEvent struct {
	eventType string
	data      []byte
	done      func()
}

// maxQueuedEvents bounds what one viewer that stopped reading can hold back.
const maxQueuedEvents = 64

// write emits a single named SSE event. It is a no-op if the sink has
// been closed (the originating connection went away). Safe to call
// concurrently with close() and with other write() calls — they
// serialise on the sink's mutex.
func (s *Sink) write(eventType string, data []byte) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	WriteSSEEvent(s.w, s.flush, eventType, data)
}

func (s *Sink) writeAsync(eventType string, data []byte) {
	if s == nil {
		return
	}
	s.asyncMu.Lock()
	s.pendingEvent, s.pendingData = eventType, data
	if s.asyncRunning {
		s.asyncMu.Unlock()
		return
	}
	s.asyncRunning = true
	s.asyncMu.Unlock()
	go func() {
		for {
			s.asyncMu.Lock()
			eventType, data := s.pendingEvent, s.pendingData
			s.pendingEvent, s.pendingData = "", nil
			if eventType == "" {
				s.asyncRunning = false
				s.asyncMu.Unlock()
				return
			}
			s.asyncMu.Unlock()
			s.write(eventType, data)
		}
	}()
}

// enqueue sends an event after the ones queued before it, without waiting for
// the viewer, and calls done, if set, once it is written. It reports false and
// drops the event when the viewer is too far behind.
func (s *Sink) enqueue(eventType string, data []byte, done func()) bool {
	s.queueMu.Lock()
	defer s.queueMu.Unlock()
	if len(s.queue) >= maxQueuedEvents {
		return false
	}
	s.queue = append(s.queue, queuedEvent{eventType, data, done})
	if !s.queueRunning {
		s.queueRunning = true
		go s.sendQueued()
	}
	return true
}

func (s *Sink) sendQueued() {
	for {
		s.queueMu.Lock()
		if len(s.queue) == 0 {
			s.queue, s.queueRunning = nil, false
			s.queueMu.Unlock()
			return
		}
		event := s.queue[0]
		s.queue = s.queue[1:]
		s.queueMu.Unlock()
		s.write(event.eventType, event.data)
		if event.done != nil {
			event.done()
		}
	}
}

// close marks the sink as closed so future write() calls become no-ops.
// Idempotent.
func (s *Sink) close() {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.closed = true
	s.mu.Unlock()
}

// Bind ties background judges to the module's lifetime.
func (s *Service) Bind(ctx context.Context) {
	s.lifeMu.Lock()
	defer s.lifeMu.Unlock()
	s.life, s.stop = context.WithCancel(ctx)
}

// Shutdown cancels every background judge and waits for them; later
// Ensure calls start none, so a reloaded composition never races one. It then
// waits for admitted audit writes, which finish under their own timeouts.
func (s *Service) Shutdown() {
	s.lifeMu.Lock()
	s.stopped = true
	if s.stop != nil {
		s.stop()
	}
	s.lifeMu.Unlock()
	s.jobs.Wait()
	s.audits.Close()
}

// audit runs an audit write in the background, joined by Shutdown so it never
// outlives state.db. After Shutdown it runs inline: a request still draining
// keeps its audit row.
func (s *Service) audit(write func()) {
	if !s.audits.Go(func(context.Context) { write() }) {
		write()
	}
}

// beginJob reserves a background judge under the lifetime, or reports
// shutdown.
func (s *Service) beginJob() (context.Context, bool) {
	s.lifeMu.Lock()
	defer s.lifeMu.Unlock()
	if s.stopped {
		return nil, false
	}
	s.jobs.Add(1)
	if s.life == nil {
		return context.Background(), true
	}
	return s.life, true
}
