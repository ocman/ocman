// Package platforms defines the multi-platform adapter contract.
//
// Terminology:
//
//   - Platform: the coding-agent tool that produces a session — OpenCode,
//     Codex, Gemini, ... This package is about platforms.
//     Every Session in ocman is owned by exactly one platform.
//   - Agent: the narrower, composer-level concept surfaced by some
//     platforms (notably OpenCode's /agent catalog: "build", "plan",
//     subagents, ...). That name is preserved in MessageData.Agent, the
//     OpenCode composer-agent catalog, and the frontend AgentPicker — it
//     describes a role within a single session, not the platform.
//   - Backend: the implementation serving a platform through ocman's internal
//     socket protocol. Legacy provider package and command names refer to this.
//   - Model provider: the LLM service, such as Anthropic or OpenAI. ProviderID
//     in model catalogs and messages identifies this service, not a platform.
//
// Every platform adapter implements Platform. HTTP handlers resolve an
// adapter for each request (from ?platform= or a reverse lookup) and
// delegate; no platform-specific code lives in the server package.
//
// See spec/multi-agent-support/architecture.md for the design rationale.
package platforms

import (
	"context"
	"io"
	"time"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/sessioncompaction"
	"github.com/ocman/ocman/internal/sessionusage"
)

// ID identifies a platform adapter, e.g. "opencode", "claudecode".
type ID string

// SessionDetail is the full response shape for fetching one session:
// session metadata, paginated messages and their parts, and composer
// defaults / context token usage.
//
// Adapters populate only the fields they support; unsupported fields
// stay at their zero value and are surfaced as null/0 on the wire per
// FR-14. Every adapter must return the same shape — handlers trust the
// typed fields rather than extracting from a map.
type SessionDetail struct {
	HistoryRetryOffset *int                        `json:"historyRetryOffset,omitempty"`
	OwnerHistoryAt     int64                       `json:"ownerHistoryAt,omitempty"` // owner clock after reading this history
	Compactions        []sessioncompaction.Entry   `json:"compactions,omitempty"`
	Creator            *SessionCreator             `json:"creator,omitempty"`
	Session            *db.Session                 `json:"session"`
	SessionTree        []db.Session                `json:"sessionTree"`
	Messages           []db.Message                `json:"messages"`
	Parts              []db.Part                   `json:"parts"`
	TotalMessages      int                         `json:"totalMessages"`
	ContextTokenCount  int64                       `json:"contextTokenCount,omitempty"`
	ReportedUsage      *sessionusage.ReportedUsage `json:"reportedUsage,omitempty"`
	DefaultAgent       string                      `json:"defaultAgent,omitempty"` // composer-agent (OpenCode "build"/"plan"/...) default
	DefaultModel       string                      `json:"defaultModel,omitempty"`
	Warnings           []SessionWarning            `json:"warnings,omitempty"`
	ConversationSource string                      `json:"-"`
}

// SessionWarning carries a non-blocking, platform-normalized condition that
// may affect the active session but should not prevent normal use.
type SessionWarning struct {
	Kind    string `json:"kind"`
	Message string `json:"message"`
}

// Capabilities describes what a platform supports. The frontend uses
// these flags (exposed via GET /api/capabilities) to gate UI without
// branching on platform identity.
//
// "AgentCatalog" here refers to a platform's composer-agent catalog —
// OpenCode's /agent endpoint with its "build"/"plan"/subagent roles.
// Platforms with no such concept report false.
type Capabilities struct {
	Handoff                 HandoffCapabilities `json:"handoff,omitzero"`
	Composer                bool                `json:"composer"`
	RespondPermission       bool                `json:"respondPermission"`
	RespondQuestion         bool                `json:"respondQuestion"`
	Abort                   bool                `json:"abort"`
	BackgroundTaskStop      bool                `json:"backgroundTaskStop"`
	BackgroundTaskLifecycle bool                `json:"backgroundTaskLifecycle"`
	Compact                 bool                `json:"compact"`
	// Fork reports whether the adapter can branch a session into a new
	// child session (Platform.ForkSession). Surfaced as caps.fork.
	Fork bool `json:"fork"`
	// ForkAtMessage reports that ForkSessionRequest.MessageID is honoured;
	// without it only the whole session forks (caps.forkAtMessage).
	ForkAtMessage bool `json:"forkAtMessage"`
	// Move reports whether the adapter can relocate a session to
	// another project directory (Platform.MoveSession). Surfaced as
	// caps.move.
	Move          bool `json:"move"`
	Events        bool `json:"events"`       // SSE stream of live session events
	AgentCatalog  bool `json:"agentCatalog"` // adapter exposes a composer-agent catalog
	ModelCatalog  bool `json:"modelCatalog"` // adapter exposes a per-session model catalog
	SlashCommands bool `json:"slashCommands"`
	// ShellExec reports whether the adapter can run raw shell
	// commands directly (bypassing the LLM) via Platform.RunShell.
	// Surfaced as caps.shellExec on the wire; the composer uses it
	// to gate `!`-prefixed input — when false, that input falls
	// through to a normal prompt.
	ShellExec bool `json:"shellExec"`
	// FileChanges reports whether the adapter can aggregate file
	// edits performed during a session into a per-file changes
	// summary (Platform.SessionChanges). Frontend hides the
	// "Changes" sidebar when false.
	FileChanges bool `json:"fileChanges"`
	// SessionInfo reports whether the adapter can produce the
	// per-session info summary (context tokens / window, configured
	// MCP servers, configured LSP servers) consumed by the right-
	// hand "Session info" panel. Frontend hides the panel for
	// platforms where this is false.
	SessionInfo bool `json:"sessionInfo"`
	// LiveConnectionHint is a short, user-facing message explaining how
	// to establish the live connection to a running agent instance when
	// it's missing. Shown by the frontend next to disabled composers.
	// Empty when the platform has no such setup step (e.g. one whose
	// live connection is based on CLI availability rather than a
	// discoverable port).
	LiveConnectionHint string `json:"liveConnectionHint,omitempty"`

	// AutoApprove reports whether this platform supports the per-session
	// auto-approve judge (POST /api/session/{id}/permissions/{pid}/judge).
	// When true the frontend shows the auto-approve toggle and "Checking..."
	// indicator on the permission prompt.
	AutoApprove bool `json:"autoApprove"`

	// PermissionRules reports whether the adapter can read and write a
	// per-session permission ruleset (Platform.PermissionRules /
	// SetPermissionRules). Frontend gates the session permission-mode
	// lock on this flag.
	PermissionRules      bool `json:"permissionRules"`
	NativeAutoPermission bool `json:"nativeAutoPermission,omitempty"`
	// ExactPatterns reports that the platform's permission patterns and
	// rules use providerprotocol's escapes (a backslash makes *, ? or
	// itself literal), so an exact "Allow always" grant never globs.
	// Without it rules follow OpenCode, where a backslash reads as "/".
	ExactPatterns bool `json:"exactPatterns,omitempty"`

	// Revert reports whether /undo and /redo (Platform revert/unrevert)
	// work; the composer hides them otherwise (FR-8).
	Revert bool `json:"revert"`

	// RuntimeRestart reports whether ocman can restart the managed
	// instance serving a session (/restart-opencode).
	RuntimeRestart bool `json:"runtimeRestart"`

	// PushPrompts reports that every prompt and its resolution reach the
	// headless and session event streams (AD-7a), so nothing polls for
	// prompt state: the frontend's dismissal polls and the Inbox
	// reconciliation skip the platform.
	PushPrompts bool `json:"pushPrompts"`
	// AutoTitle supports a guarded, background-generated session title.
	AutoTitle bool `json:"autoTitle"`
	// Asides reports that /btw side questions can run in a helper that is
	// guaranteed to have no tools (ToolFreeHelper). The canonical adapter
	// derives it; integrations do not set it.
	Asides bool `json:"asides"`
}

// LiveState captures in-memory live status for a session, updated by
// out-of-band events (e.g. platform hooks). Adapters that don't track
// live state return nil from LiveStatus.
type LiveState struct {
	BackgroundTaskCount    int       `json:"backgroundTaskCount,omitempty"`
	BackgroundServiceCount int       `json:"backgroundServiceCount,omitempty"`
	Status                 string    `json:"status"` // "busy", "waiting", "done", "error"
	ResetsAt               int64     `json:"resetsAt,omitempty"`
	PendingPermission      bool      `json:"pendingPermission"`
	PendingQuestion        bool      `json:"pendingQuestion"`
	LastEventAt            time.Time `json:"lastEventAt"`
	// CurrentTools lists tool calls that are currently running on
	// behalf of this session's subagents (Task tool_use blocks).
	// Populated from PreToolUse / PostToolUse / SubagentStop
	// hooks; empty when no live tool activity has been observed.
	// Consumed by the frontend to render a live list of tool calls
	// under a running subagent Task.
	CurrentTools []LiveTool `json:"currentTools,omitempty"`
}

// LiveTool describes one in-flight tool call observed via hook events.
// Scoped to a parent session, optionally keyed by SubagentID so the
// renderer can correlate it with the specific Task tool_use that
// spawned it. Adapters without a sub-agent concept leave SubagentID
// empty.
type LiveTool struct {
	// SubagentID correlates this tool call with the Task tool_use
	// that spawned the sub-agent. Derived by the platform adapter from
	// the hook's transcript path.
	SubagentID string `json:"subagentId,omitempty"`

	// ToolName is the raw tool identifier (e.g. "Read", "Grep").
	ToolName string `json:"toolName"`

	// Summary is an optional one-line description of what the tool
	// is doing — for Read it's the target path, for Bash the command,
	// etc. Best-effort; may be empty.
	Summary string `json:"summary,omitempty"`

	// StartedAt is when PreToolUse for this tool fired.
	StartedAt time.Time `json:"startedAt"`
}

// PermissionRefresher is implemented by platforms that can re-read the
// owner's live permission list. Unlike ListPermissions, which may serve an
// observed cache, a successful result's absence means the prompt resolved.
type PermissionRefresher interface {
	RefreshPermissions(ctx context.Context, sessionID string) ([]LivePrompt, error)
}

// ReplyOutcomeReporter is implemented by platforms whose prompt replies can
// fail ambiguously. ReplyOutcomes is false when a failed reply in sessionID
// may still have reached the agent without saying so (ErrReplyUnrecorded):
// an automatic reply's provenance could not be kept, so callers leave the
// prompt to the user.
type ReplyOutcomeReporter interface {
	ReplyOutcomes(ctx context.Context, sessionID string) bool
}

// Integration is what a native platform module provides: identity, capability
// flags, a runtime inventory for migration and safety probes, live observation,
// prompts and execution. It has no persisted browsing reads; those belong to the
// canonical adapter, which serves them from statev2.
//
// Methods must be goroutine-safe and responsive to context cancellation.
// Capability-gated methods return ErrUnsupported when unsupported.
type Integration interface {
	// ID returns the stable string identifier used in URLs and state.db.
	ID() ID

	// DisplayName returns a human-readable name for UI.
	DisplayName() string

	// Available reports whether this integration has a usable source or
	// running instances.
	Available(ctx context.Context) bool

	// Capabilities returns the capability flags for this platform.
	Capabilities() Capabilities

	// Sessions is the native runtime inventory, filtered by dir (empty = all)
	// and updated-after timestamp (0 = all). Only identity migration and
	// runtime-safety probes read it; it is never a browsing source.
	Sessions(ctx context.Context, dir string, since int64) ([]db.Session, error)

	// LiveStatus returns in-memory live status for a session (nil if
	// none). Cheap: does not touch disk.
	LiveStatus(sessionID string) *LiveState

	// ListPermissions returns pending permission prompts for the session.
	ListPermissions(ctx context.Context, sessionID string) ([]LivePrompt, error)

	// ListQuestions returns pending question prompts for the session.
	ListQuestions(ctx context.Context, sessionID string) ([]LivePrompt, error)

	// --- Mutating session operations ---

	// SendMessage submits a composer message to the session.
	SendMessage(ctx context.Context, req SendMessageRequest) error

	// ExecuteCommand runs a slash command.
	ExecuteCommand(ctx context.Context, req ExecuteCommandRequest) error

	// RunShell executes a raw shell command in the session's
	// working directory, bypassing the LLM. Adapters whose
	// platform has no shell-tool primitive return ErrUnsupported;
	// gated by Capabilities.ShellExec.
	RunShell(ctx context.Context, req RunShellRequest) error

	// RespondPermission replies to a pending permission prompt.
	RespondPermission(ctx context.Context, req RespondPermissionRequest) error

	// RespondQuestion replies to a pending question prompt.
	RespondQuestion(ctx context.Context, req RespondQuestionRequest) error

	// RejectQuestion dismisses a pending question prompt.
	RejectQuestion(ctx context.Context, req RejectQuestionRequest) error

	// Abort cancels an in-flight response.
	Abort(ctx context.Context, req AbortRequest) error

	// RenameSession sets a new title for a session.
	RenameSession(ctx context.Context, req RenameSessionRequest) error

	// PermissionRules returns the session's permission ruleset. A nil
	// or empty slice means the session inherits the platform's
	// configured defaults. Gated by Capabilities.PermissionRules.
	PermissionRules(ctx context.Context, sessionID string) ([]PermissionRule, error)

	// SetPermissionRules replaces the session's permission ruleset.
	// An empty ruleset restores the configured defaults. Gated by
	// Capabilities.PermissionRules.
	SetPermissionRules(ctx context.Context, req SetPermissionRulesRequest) error

	// Compact compacts the session's history.
	Compact(ctx context.Context, req CompactRequest) error

	// ForkSession branches a session into a new child session and
	// returns the new session's ID. Gated by Capabilities.Fork.
	ForkSession(ctx context.Context, req ForkSessionRequest) (*CreateSessionResponse, error)

	// MoveSession relocates a session to another project directory on
	// the same host. Gated by Capabilities.Move.
	MoveSession(ctx context.Context, req MoveSessionRequest) error

	// CreateSession creates a new session and returns its ID. The
	// directory comes from the request; the adapter is free to apply
	// platform-specific defaults.
	CreateSession(ctx context.Context, req CreateSessionRequest) (*CreateSessionResponse, error)

	// --- Streaming ---

	// ProxyEvents streams live session events to w (Server-Sent
	// Events format is the caller's responsibility). Blocks until
	// the upstream connection closes or ctx is cancelled.
	ProxyEvents(ctx context.Context, sessionID string, w io.Writer, flush func()) error
}

// Platform is the application-facing session contract served by the
// registry: canonical adapters and remote proxies. Sessions here are the
// persisted browsing list.
type Platform interface {
	Integration
	Browsing
}

// Browsing is the persisted read surface served from statev2 by canonical
// adapters, or by an authenticated owner for remote proxies.
type Browsing interface {
	// Session returns full detail for a single session.
	Session(ctx context.Context, id string, limit, offset int) (*SessionDetail, error)

	// Owns reports whether this adapter is the owning platform for the
	// given session ID. It must be cheap and must not make HTTP calls or
	// run external processes. Returning false on any error is acceptable.
	Owns(ctx context.Context, sessionID string) bool

	// SessionsInactiveBefore returns archive candidates for the
	// background auto-archive job.
	SessionsInactiveBefore(ctx context.Context, cutoff int64) ([]db.SessionArchiveCandidate, error)

	// SessionChanges aggregates every file-touching tool call in the
	// session into a per-file changes summary. Adapters that don't
	// support this return ErrUnsupported; the HTTP layer translates
	// that into Supported=false on the wire.
	SessionChanges(ctx context.Context, sessionID string) (*SessionChanges, error)

	// SessionInfo returns the "Session info" panel snapshot: context-window
	// usage, MCP servers and LSP servers. Adapters that don't expose this
	// return ErrUnsupported.
	SessionInfo(ctx context.Context, sessionID string) (*SessionInfo, error)

	// --- Session-scoped catalogs ---

	// AgentCatalog returns the platform's composer-agent catalog for
	// the given session (OpenCode: "build", "plan", subagents).
	// Platforms without the concept return nil, nil (empty slice).
	AgentCatalog(ctx context.Context, sessionID string) ([]AgentCatalogEntry, error)

	// SlashCommands returns available slash commands for the session.
	SlashCommands(ctx context.Context, sessionID string) ([]SlashCommandEntry, error)

	// SessionModels returns the session's model picker list.
	SessionModels(ctx context.Context, sessionID string) (*SessionModelsResponse, error)

	// DirectoryCatalog returns the agent, command and model catalogs for
	// a directory that has no session yet (the new-conversation
	// composer). Platforms without live catalogs return the historical
	// model list with LiveConnection=false.
	DirectoryCatalog(ctx context.Context, req DirectoryCatalogRequest) (*DirectoryCatalog, error)
}

// SessionLifecycle is the bounded read behind follow-up queue decisions:
// the settled status plus the latest message's identity. No parts, no
// session tree, no costs.
type SessionLifecycle struct {
	Status               db.SessionStatus `json:"status"`
	LatestMessageID      string           `json:"latestMessageId,omitempty"`
	LatestMessageCreated int64            `json:"latestMessageCreated,omitempty"`
	LatestMessageRole    string           `json:"latestMessageRole,omitempty"`
	// ReadOnly marks a session ocman can observe but not drive (a Claude
	// session started in a terminal): sends and queued follow-ups are refused.
	ReadOnly bool `json:"readOnly,omitempty"`
	// External marks a session another program started and ocman has not
	// continued yet. The user's next message can, but nothing automatic may
	// send to it or remove its checkout: its real status is unknown.
	External bool `json:"external,omitempty"`
}

// LifecycleReader is optional: adapters that can read a session's
// lifecycle in time independent of transcript size implement it. An owner
// that cannot answer (an older remote) returns ErrUnsupported and callers
// fall back to Session.
type LifecycleReader interface {
	SessionLifecycle(ctx context.Context, sessionID string) (*SessionLifecycle, error)
}
