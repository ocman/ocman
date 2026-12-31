package platforms

import (
	"context"
	"time"
)

// This file defines the request/response value types passed across the
// Platform operation methods. Keeping them here (instead of in
// platform.go) lets Platform's method list read as documentation of
// supported operations.
//
// Shape rule: each operation type is a plain struct of scalars + small
// slices. Adapters translate them into whatever the backing platform
// expects. Nothing in here is agent-specific; anything platform-specific
// goes in the adapter's package.

// SendMessageRequest is a composer message submission. The caller has
// already resolved the session and its owning platform; directory is
// not on the wire because the adapter already knows it.
type SendMessageRequest struct {
	SessionID string
	Message   string
	Images    []ImageAttachment
	// FirstPrompt allows cold project initialization during initial delivery.
	// Follow-ups leave it false and retain the adapter's ordinary timeout.
	FirstPrompt bool `json:",omitempty"`
	// Model is a "provider/model" string (platforms that don't use
	// providers may interpret it as just the model).
	Model string
	// ExactModel forbids project defaults and cooldown fallthrough from replacing
	// an explicit model. Used when launching a user-requested model via MCP.
	ExactModel bool `json:",omitempty"`
	// Agent is the composer-level role (OpenCode: "build", "plan",
	// subagent name). Empty = platform default. Platforms without a
	// composer-agent concept ignore this field.
	Agent string
	// Reasoning is the model variant / thinking-budget level to use
	// (e.g. "high", "max", "low"). Empty = platform default. Only
	// meaningful when the model exposes variants.
	Reasoning string
	// Delivery "queue" asks the platform to hold the message natively
	// until the session's turn ends. Platforms without a native
	// follow-up queue return ErrUnsupported and the caller falls back to
	// ocman's own queue. Empty = deliver now.
	Delivery string `json:",omitempty"`
	// PreserveSelections retains the runtime's current model, agent and variant,
	// bypassing project defaults and provider fallthrough. Overrides must be empty.
	PreserveSelections bool `json:",omitempty"`
	// ExpandAsides quotes the side questions a user references as @btw-N.
	// Only messages written by the user set it: text from other agents,
	// webhooks or pull requests must not pull in an aside. The shared send
	// path expands the message and clears it.
	ExpandAsides bool `json:",omitempty"`
	// Automatic marks a message no user sent, from another agent or a routine.
	// A platform refuses it with ErrUserMustContinue rather than continue a
	// session that SessionLifecycle.External describes.
	Automatic bool `json:",omitempty"`
}

// NativeQueue is implemented by adapters whose platform can hold
// follow-up messages itself (OpenCode v2's session inbox). The handlers
// list and cancel those alongside ocman's own queue.
type NativeQueue interface {
	// NativeQueued lists the session's natively held follow-ups, oldest
	// first. ErrUnsupported when the session's platform has no queue.
	NativeQueued(ctx context.Context, sessionID string) ([]NativeQueuedMessage, error)
	// CancelNativeQueued drops one held follow-up.
	CancelNativeQueued(ctx context.Context, req CancelNativeQueuedRequest) error
}

// NativeQueuedMessage is one follow-up held by the platform.
type NativeQueuedMessage struct {
	ID        string `json:"id"`
	Text      string `json:"text"`
	HasImages bool   `json:"hasImages"`
	CreatedAt int64  `json:"createdAt"`
}

// CancelNativeQueuedRequest drops a natively held follow-up.
type CancelNativeQueuedRequest struct {
	RequireReceipt bool `json:"requireReceipt,omitempty"`
	SessionID      string
	ID             string
}

// ImageAttachment is one inline image included with a composer message.
type ImageAttachment struct {
	URL  string
	Mime string
}

// ExecuteCommandRequest runs a slash command within a session.
type ExecuteCommandRequest struct {
	SessionID string
	Command   string
	Arguments string
	Model     string
	Agent     string
	Reasoning string
}

// RunShellRequest runs a raw shell command in the session's working
// directory, bypassing the LLM. Used by composers that route `!`-
// prefixed input directly to the platform's shell-tool primitive
// (e.g. OpenCode's POST /session/{id}/shell).
//
// Agent picks the role the synthesised assistant message is attributed
// to ("build" / "plan" / subagent name on OpenCode). Platforms without
// a composer-agent concept ignore it.
type RunShellRequest struct {
	SessionID string
	Command   string
	Agent     string
}

// CompactRequest compacts (summarizes) the session history.
type CompactRequest struct {
	SessionID  string
	ProviderID string
	ModelID    string
}

// RespondPermissionRequest answers a pending permission prompt.
type RespondPermissionRequest struct {
	SessionID    string
	PermissionID string
	Reply        string // "once", "always", "reject"
	// ByPlugin attributes the reply to a plugin instead of the user. Only the
	// host's plugin broker sets it; it is never read from or sent to a peer.
	ByPlugin bool `json:"-"`
	// Prompt is the pending prompt a plugin answers, for the approval audit.
	Prompt LivePrompt `json:"-"`
}

// RespondQuestionRequest submits answers to a pending question prompt.
type RespondQuestionRequest struct {
	SessionID string
	RequestID string
	Answers   [][]string
}

// RejectQuestionRequest dismisses a pending question prompt.
type RejectQuestionRequest struct {
	SessionID string
	RequestID string
}

// AbortRequest aborts an in-flight session response.
type AbortRequest struct {
	SessionID string
	// TaskID limits cancellation to one background task. Never fall back to aborting the session.
	TaskID string `json:",omitempty"`
}

// DisposeSessionRequest permanently removes a session that must not remain usable.
// Port may be supplied by the creator before the session is visible in storage.
type DisposeSessionRequest struct {
	SessionID string
	Port      string
}

// SessionDisposer is implemented by platforms that can permanently remove sessions.
type SessionDisposer interface {
	DisposeSession(context.Context, DisposeSessionRequest) error
}

// RevertSessionRequest restores the working tree and transcript to before a message.
type RevertSessionRequest struct {
	SessionID string
	MessageID string
}

// UnrevertSessionRequest restores messages previously reverted in a session.
type UnrevertSessionRequest struct {
	SessionID string
}

// SessionReverter is implemented by platforms with a live session-history API.
type SessionReverter interface {
	Revert(context.Context, RevertSessionRequest) error
	Unrevert(context.Context, UnrevertSessionRequest) error
}

// RenameSessionRequest sets a new title for a session.
type RenameSessionRequest struct {
	OnlyIfUntitled bool `json:"onlyIfUntitled,omitempty"`
	SessionID      string
	Title          string
}

// ForkSessionRequest branches a session into a new child session,
// optionally from a specific message in the timeline. An empty
// MessageID forks from the current HEAD.
type ForkSessionRequest struct {
	Creation  *CreationIdentity `json:"creation,omitempty"`
	SessionID string
	MessageID string // optional; empty = fork from HEAD
}

// MoveSessionRequest relocates a session to a different project
// directory on the same host.
type MoveSessionRequest struct {
	SessionID string
	Directory string
}

// PermissionRule is one entry in a session's permission ruleset:
// which permission (tool) it applies to, a glob pattern for the
// argument, and what happens on match. Mirrors OpenCode's
// PermissionRule shape.
type PermissionRule struct {
	Permission string `json:"permission"`
	Pattern    string `json:"pattern"`
	Action     string `json:"action"` // "allow" | "deny" | "ask"
}

// SetPermissionRulesRequest replaces a session's permission ruleset.
// An empty Rules slice restores the platform's configured defaults.
type SetPermissionRulesRequest struct {
	SessionID string
	Rules     []PermissionRule
	// NativeMode changes only the native engine, preserving the ocman ruleset.
	NativeMode *string `json:",omitempty"`
}

// CreateSessionRequest creates a new session on the owning platform.
// Unlike the other request types, this one doesn't reference an
// existing session — the handler picks the platform from the
// ?platform= query or defaults to a single registered one.
type CreateSessionRequest struct {
	NativeID  string            `json:"-"` // Integration-local, never accepted from REST/RPC or included in intent fingerprints.
	Creation  *CreationIdentity `json:"creation,omitempty"`
	Directory string
	Title     string // Optional custom title for the new session
	// Port is an optional already-known OpenCode port. When set, the
	// adapter skips port discovery (no lsof scan) and creates the
	// session on this instance — used for worktree sessions rooted at
	// a directory other than the process launch cwd.
	Port string `json:"port,omitempty"`
}

// CreateSessionResponse is the minimal payload returned after creating
// a session — the ID the caller can now use for subsequent requests.
type CreateSessionResponse struct {
	ID                   string `json:"id"`
	ConfigurationApplied bool   `json:"configurationApplied,omitempty"`
	Replayed             bool   `json:"replayed,omitempty"`
}

// AgentCatalogEntry is one entry in a platform's composer-agent
// catalog (OpenCode: "build", "plan", subagents). Platforms that don't
// have a composer-agent concept return an empty slice.
type AgentCatalogEntry struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Model       string `json:"model,omitempty"`
	Color       string `json:"color,omitempty"`
	Kind        string `json:"kind,omitempty"` // "primary" / "subagent" / ...
	// Mode mirrors OpenCode's `mode` field ("primary" / "subagent" /
	// "all"). The frontend picker sections on this.
	Mode string `json:"mode,omitempty"`
	// Hidden marks agents OpenCode surfaces only in search (native
	// helpers like "title" / "summary" / "compaction").
	Hidden bool `json:"hidden,omitempty"`
	// BuiltIn marks OpenCode's native agents (vs. user/project agents).
	BuiltIn bool `json:"builtIn,omitempty"`
}

// SlashCommandEntry describes one slash command available to a session.
type SlashCommandEntry struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Template    string `json:"template,omitempty"`
	// Source is the OpenCode command origin: "command", "mcp", or
	// "skill". Skills (source == "skill") back the /skills picker.
	Source        string `json:"source,omitempty"`
	HasSkillFiles bool   `json:"hasSkillFiles,omitempty"`
	SkillPath     string `json:"-"` // Owner-local path from the trusted catalog, never a client input.
}

// SessionModel represents one selectable model for a session.
type SessionModel struct {
	// Platform is the base platform the model runs on, set where models of
	// several platforms are listed together (a new conversation's catalog);
	// the reference to send is QualifyModel(Platform, Provider/Model).
	Platform          string   `json:"platform,omitempty"`
	PlatformName      string   `json:"platformName,omitempty"`
	Provider          string   `json:"provider"`
	ProviderName      string   `json:"providerName,omitempty"`
	Model             string   `json:"model"`
	ModelName         string   `json:"modelName,omitempty"`
	RecentRank        int      `json:"recentRank,omitempty"`
	IsSessionDefault  bool     `json:"isSessionDefault,omitempty"`
	IsProviderDefault bool     `json:"isProviderDefault,omitempty"`
	IsAvailable       bool     `json:"isAvailable"`
	IsFavorite        bool     `json:"isFavorite,omitempty"`
	Reasoning         []string `json:"reasoning,omitempty"`
	// IsDefaultEligible distinguishes live catalog models from historical/custom
	// IDs that remain manually selectable. Nil means catalog eligibility is unknown.
	IsDefaultEligible *bool `json:"isDefaultEligible,omitempty"`
	// Description is an optional usage hint shown under the model's name.
	Description string `json:"description,omitempty"`
	// Hidden entries only resolve names and options of a model stored under
	// another id (e.g. an alias's resolved model); pickers leave them out.
	Hidden bool `json:"hidden,omitempty"`
	// CooldownUntil is when the provider's active cooldown expires; nil
	// when it has none.
	CooldownUntil *time.Time `json:"cooldownUntil,omitempty"`
}

// SessionModelsResponse is the full response for the session models
// endpoint.
type SessionModelsResponse struct {
	SessionDefault   string            `json:"sessionDefault,omitempty"`
	ProviderDefaults map[string]string `json:"providerDefaults,omitempty"`
	HasProviders     bool              `json:"hasProviders"`
	Models           []SessionModel    `json:"models"`
}

// DirectoryCatalogRequest names the directory a new conversation will start
// in. An empty directory reads the owner's default location before a clone.
// Port, when known (the caller just ensured the instance), pins the
// instance so a freshly launched one is not missed by cached discovery.
type DirectoryCatalogRequest struct {
	Directory string `json:"directory"`
	Port      string `json:"port,omitempty"`
	// ModelsOnly skips ancillary catalog reads when supported by the adapter.
	ModelsOnly bool `json:"modelsOnly,omitempty"`
}

// DirectoryCatalog is the composer catalog for a directory that has no
// session yet: what the new-conversation composer offers before the first
// prompt creates the session.
type DirectoryCatalog struct {
	Agents   []AgentCatalogEntry    `json:"agents"`
	Commands []SlashCommandEntry    `json:"commands"`
	Models   *SessionModelsResponse `json:"models"`
	// DefaultAgent / DefaultModel mirror SessionDetail's fields for a
	// directory without a session (most recent use in that directory).
	DefaultAgent string `json:"defaultAgent,omitempty"`
	DefaultModel string `json:"defaultModel,omitempty"`
	// LiveConnection reports whether an instance was reachable for the
	// directory; false leaves the catalogs at their historical fallbacks.
	LiveConnection bool `json:"liveConnection"`
}

// LivePrompt is one pending permission/question prompt from a running
// platform instance.
type LivePrompt map[string]interface{}

// StringField returns the string at key, or "" when absent or not a string.
func (p LivePrompt) StringField(key string) string {
	value, _ := p[key].(string)
	return value
}

// StringsField returns the strings listed at key, skipping non-string items.
// It is nil when the key is absent or not a list.
func (p LivePrompt) StringsField(key string) []string {
	switch values := p[key].(type) {
	case []string:
		return values
	case []any:
		out := make([]string, 0, len(values))
		for _, value := range values {
			if text, ok := value.(string); ok {
				out = append(out, text)
			}
		}
		return out
	default:
		return nil
	}
}
