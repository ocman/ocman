// Package sessionsvc owns session-mutation semantics — input
// validation, adapter selection, and side-effect hooks — so the REST
// handlers, the MCP tools, and the remote gRPC server share one code
// path.
package sessionsvc

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/ocman/ocman/internal/module"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/platforms/identity"
	"github.com/ocman/ocman/internal/platforms/owned"
)

// Registry is the consumer-side subset of *platforms.Registry the
// service needs.
type Registry = platforms.SessionRegistry

// Hooks are optional callbacks fired around mutations. Nil fields are
// skipped. They exist so transport-independent side effects (auto-approve
// judge cancellation, projects-index refresh) fire no matter which
// transport initiated the mutation.
type Hooks struct {
	BeginActivity  func(context.Context, platforms.Platform, string) (context.Context, func(), error)
	BeginDirectory func(context.Context, platforms.Platform, string) (context.Context, func(), error)
	BeginTurn      func(context.Context, platforms.ID) (func(), error)
	CreateOutcome  func(platforms.Platform, error)
	BeginAbort     func(platforms.Platform, string) func(bool)
	// PermissionReplied fires after the owning adapter is resolved and
	// before a permission reply is forwarded to it. The server wires
	// this to cancelAutoApprove: the user has decided, so the AI
	// judge's verdict must not race their answer.
	PermissionReplied func(sessionID, permissionID string)
	// PluginPermissionReply fires just before a plugin's reply is forwarded.
	// The returned function takes the outcome. Between the two, an observed
	// reply event can be the plugin's own and must not be credited to the user.
	PluginPermissionReply func(context.Context, platforms.ID, platforms.RespondPermissionRequest) func(context.Context, error)
	// PermissionReplySucceeded fires only after the adapter accepted the
	// complete reply. Its bounded detached context preserves audit capture
	// when the initiating request is canceled immediately after success.
	PermissionReplySucceeded func(context.Context, platforms.ID, platforms.RespondPermissionRequest)
	// PermissionRulesChanged fires after a session's permission rules were
	// written, so prompts already pending can be re-evaluated against them.
	PermissionRulesChanged func(ctx context.Context, p platforms.Platform, sessionID string)
	// SessionCreated fires after a session is successfully created or
	// moved. Info carries what the service knows without extra I/O so
	// the server can broadcast a provisional list row the frontend can
	// show before the authoritative refetch lands.
	SessionCreated func(info CreatedSession)
	// ArchiveCreated archives a session whose creation request asked for it,
	// before the creation commits. A failure disposes the session; without the
	// hook, archived creation is unsupported.
	ArchiveCreated   func(ctx context.Context, platform, sessionID string) error
	FirstPromptAdded func(context.Context, module.FirstPromptAdded)
	// ProjectModels returns the ordered model list configured for dir's
	// project (nil when none) and whether its fallthrough is switched
	// off. Its first entry fills a prompt or command that names no model;
	// the rest replace a cooled-down provider. Must be cheap: it runs on
	// every send.
	ProjectModels func(ctx context.Context, dir string) (models []string, off bool)
	// CooldownTimes returns the patience threshold (the floor of every
	// cooldown) and the fallback used when no reset time is known. Read
	// on each RecordCooldown so settings edits apply immediately.
	CooldownTimes func(ctx context.Context) (patience, fallback time.Duration)
}

// Service validates and dispatches session mutations to the owning
// platform adapter.
type Service struct {
	registry Registry
	hooks    Hooks
	// sessionDirs caches owner-qualified native session keys to directories for project-default
	// resolution; Move drops the entry.
	sessionDirs        sync.Map
	cooldowns          cooldowns
	routinePublication routinePublication
	firstPrompts       sync.Map
	identities         *owned.IdentityGateway
	connections        *connectionRouting
	creations          creationLocks
}

// New builds a Service over the given registry.
func New(registry Registry, hooks Hooks) *Service {
	return &Service{registry: registry, hooks: hooks}
}

// KnownPlatform reports whether platformID names a registered adapter,
// answering from the same registry Create validates against. Transports
// use it to reject a request *before* performing side effects that
// Create would only reject afterwards (#533).
//
// An empty id is "known": Create auto-picks when exactly one platform is
// available, and reports its own validation error otherwise.
func (s *Service) KnownPlatform(platformID string) bool {
	if platformID == "" {
		return true
	}
	if s == nil || s.registry == nil {
		return false
	}
	if s.connections != nil && localConnectionScope(platformID) {
		_, err := s.connections.router.Resolve(context.Background(), connectionReference(platformID))
		return err == nil
	}
	_, ok := s.registry.Get(platforms.ID(platformID))
	return ok
}

// ValidationError marks bad caller input. Transports map it to their
// native shape: HTTP 400, gRPC InvalidArgument.
type ValidationError struct{ msg string }

func (e *ValidationError) Error() string { return e.msg }

func validation(msg string) error { return &ValidationError{msg: msg} }

// ErrNoPlatformAvailable is returned by Create when no registered
// platform is available. HTTP maps it to 503.
var ErrNoPlatformAvailable = errors.New("no platform available to create a session")

// ConfiguredSessionCleanupError preserves the session identity when permission
// installation and immediate disposal both fail.
type ConfiguredSessionCleanupError struct {
	SessionID string
	Err       error
}

func (e *ConfiguredSessionCleanupError) Error() string { return e.Err.Error() }
func (e *ConfiguredSessionCleanupError) Unwrap() error { return e.Err }

// resolve returns the adapter for a session. A non-empty platformID is
// honoured first (AD-2b: two hosts may share a session_id, so remote
// sessions must be addressed by their compound platform key); otherwise
// the registry's reverse lookup decides ownership.
func (s *Service) resolve(ctx context.Context, sessionID, platformID string) (platforms.Platform, error) {
	if identity.IsPendingReference(sessionID) {
		return nil, platforms.ErrPlatformUnreachable
	}
	if s.connections != nil {
		return s.resolveConnectionSession(ctx, sessionID, platformID)
	}
	if s.registry.CanonicalSessionIDs() {
		return s.identities.OwnerPlatform(ctx, sessionID, platformID)
	}
	if platformID != "" {
		p, ok := s.registry.Get(platforms.ID(platformID))
		if !ok {
			return nil, fmt.Errorf("unknown platform %q: %w", platformID, platforms.ErrNotFound)
		}
		return p, nil
	}
	p, ok := s.registry.PlatformForSession(ctx, sessionID)
	if !ok {
		return nil, fmt.Errorf("no platform owns session %q: %w", sessionID, platforms.ErrNotFound)
	}
	return p, nil
}

// ExecuteCommand runs a slash command in a session.
func (s *Service) ExecuteCommand(ctx context.Context, platformID string, req platforms.ExecuteCommandRequest) error {
	if req.Command == "" {
		return validation("command is required")
	}
	ctx, p, finish, err := s.resolveTurn(ctx, req.SessionID, platformID)
	if err != nil {
		return err
	}
	defer finish()
	if req.Model, err = s.sessionModel(ctx, p, req.SessionID, req.Model); err != nil {
		return err
	}
	return s.deliverFirstPrompt(ctx, p, req.SessionID, strings.TrimSpace("/"+req.Command+" "+req.Arguments), func() error { return p.ExecuteCommand(ctx, req) })
}

// RunShell runs a raw shell command in the session's working directory.
func (s *Service) RunShell(ctx context.Context, platformID string, req platforms.RunShellRequest) error {
	if strings.TrimSpace(req.Command) == "" {
		return validation("command is required")
	}
	ctx, p, finish, err := s.resolveTurn(ctx, req.SessionID, platformID)
	if err != nil {
		return err
	}
	defer finish()
	return p.RunShell(ctx, req)
}

// Rename changes a session's title.
func (s *Service) Rename(ctx context.Context, platformID string, req platforms.RenameSessionRequest) error {
	if req.Title == "" {
		return validation("title is required")
	}
	ctx, p, finish, err := s.resolveMutation(ctx, req.SessionID, platformID)
	if err != nil {
		return err
	}
	defer finish()
	return p.RenameSession(ctx, req)
}

// Abort cancels a session's in-flight turn.
func (s *Service) Abort(ctx context.Context, platformID string, req platforms.AbortRequest) error {
	ctx, p, finish, err := s.resolveActivity(ctx, req.SessionID, platformID)
	if err != nil {
		return err
	}
	defer finish()
	if req.TaskID != "" && !p.Capabilities().BackgroundTaskStop {
		return platforms.ErrUnsupported
	}
	var observe func(bool)
	if req.TaskID == "" && s.hooks.BeginAbort != nil {
		observe = s.hooks.BeginAbort(p, req.SessionID)
	}
	err = p.Abort(ctx, req)
	if observe != nil {
		observe(err == nil)
	}
	return err
}

// Dispose permanently removes a session so it can no longer be discovered or used.
func (s *Service) Dispose(ctx context.Context, platformID string, req platforms.DisposeSessionRequest) error {
	if req.SessionID == "" {
		return validation("session ID is required")
	}
	ctx, p, finish, err := s.resolveMutation(ctx, req.SessionID, platformID)
	if err != nil {
		return err
	}
	defer finish()
	disposer, ok := p.(platforms.SessionDisposer)
	if !ok {
		return platforms.ErrUnsupported
	}
	err = disposer.DisposeSession(ctx, req)
	var upstream *platforms.UpstreamError
	if errors.As(err, &upstream) && upstream.Status == 404 {
		return nil
	}
	return err
}

// Revert restores the session and working tree to before a message.
func (s *Service) Revert(ctx context.Context, platformID string, req platforms.RevertSessionRequest) error {
	if req.SessionID == "" || req.MessageID == "" {
		return validation("session ID and message ID are required")
	}
	ctx, p, finish, err := s.resolveMutation(ctx, req.SessionID, platformID)
	if err != nil {
		return err
	}
	defer finish()
	reverter, ok := p.(platforms.SessionReverter)
	if !ok {
		return platforms.ErrUnsupported
	}
	return reverter.Revert(ctx, req)
}

// Unrevert restores messages previously reverted in a session.
func (s *Service) Unrevert(ctx context.Context, platformID string, req platforms.UnrevertSessionRequest) error {
	if req.SessionID == "" {
		return validation("session ID is required")
	}
	ctx, p, finish, err := s.resolveMutation(ctx, req.SessionID, platformID)
	if err != nil {
		return err
	}
	defer finish()
	reverter, ok := p.(platforms.SessionReverter)
	if !ok {
		return platforms.ErrUnsupported
	}
	return reverter.Unrevert(ctx, req)
}

// Compact compacts a session's history.
func (s *Service) Compact(ctx context.Context, platformID string, req platforms.CompactRequest) error {
	if req.ProviderID == "" || req.ModelID == "" {
		return validation("providerID and modelID are required")
	}
	ctx, p, finish, err := s.resolveTurn(ctx, req.SessionID, platformID)
	if err != nil {
		return err
	}
	defer finish()
	return p.Compact(ctx, req)
}

// Move relocates a session to another project directory on the same
// host.
func (s *Service) Move(ctx context.Context, platformID string, req platforms.MoveSessionRequest) error {
	if strings.TrimSpace(req.Directory) == "" {
		return validation("directory is required")
	}
	ctx, p, finish, err := s.resolveMutation(ctx, req.SessionID, platformID)
	if err != nil {
		return err
	}
	defer finish()
	if err := p.MoveSession(ctx, req); err != nil {
		return err
	}
	s.sessionDirs.Delete(sessionCacheKey{p.ID(), req.SessionID})
	// A move changes which project row the session belongs to; refresh
	// the projects index just like session creation does.
	if s.hooks.SessionCreated != nil {
		s.hooks.SessionCreated(CreatedSession{ID: req.SessionID, Platform: string(p.ID()), Directory: req.Directory})
	}
	return nil
}

// SetPermissionRules replaces a session's permission rules. Rules are
// normalized in place: an empty pattern defaults to "*".
func (s *Service) SetPermissionRules(ctx context.Context, platformID string, req platforms.SetPermissionRulesRequest) error {
	if err := validateNativePermissionUpdate(req); err != nil {
		return err
	}
	// Bound submitted updates, not internally generated creation profiles.
	if len(req.Rules) > 100 {
		return validation("too many rules")
	}
	if err := normalizePermissionRules(req.Rules); err != nil {
		return err
	}
	ctx, p, finish, err := s.resolveMutation(ctx, req.SessionID, platformID)
	if err != nil {
		return err
	}
	defer finish()
	if req.NativeMode != nil && !p.Capabilities().NativeAutoPermission {
		return platforms.ErrUnsupported
	}
	if err := p.SetPermissionRules(ctx, req); err != nil {
		return err
	}
	if s.hooks.PermissionRulesChanged != nil {
		s.hooks.PermissionRulesChanged(ctx, p, req.SessionID)
	}
	return nil
}

func normalizePermissionRules(rules []platforms.PermissionRule) error {
	for i := range rules {
		rule := &rules[i]
		if rule.Permission == "" {
			return validation("rule permission is required")
		}
		if rule.Pattern == "" {
			rule.Pattern = "*"
		}
		switch rule.Action {
		case "allow", "deny", "ask":
		default:
			return validation("invalid rule action: expected allow, deny, or ask")
		}
	}
	return nil
}

// RespondPermission replies to a pending permission prompt.
func (s *Service) RespondPermission(ctx context.Context, platformID string, req platforms.RespondPermissionRequest) error {
	switch req.Reply {
	case "once", "always", "reject":
	default:
		return validation("invalid reply value: expected once, always, or reject")
	}
	if req.PermissionID == "" {
		return validation("permission ID is required")
	}
	ctx, p, finish, err := s.resolveActivity(ctx, req.SessionID, platformID)
	if err != nil {
		return err
	}
	defer finish()
	if s.hooks.PermissionReplied != nil {
		s.hooks.PermissionReplied(req.SessionID, req.PermissionID)
	}
	settle := func(context.Context, error) {}
	if req.ByPlugin && s.hooks.PluginPermissionReply != nil {
		settle = s.hooks.PluginPermissionReply(ctx, p.ID(), req)
	}
	err = p.RespondPermission(ctx, req)
	hookCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	settle(hookCtx, err)
	if err != nil {
		return err
	}
	if s.hooks.PermissionReplySucceeded != nil {
		s.hooks.PermissionReplySucceeded(hookCtx, p.ID(), req)
	}
	return nil
}
