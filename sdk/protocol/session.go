package protocol

import (
	"bytes"
	"encoding/json"
	"io"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"
)

// SessionCapability is session.v1, versioned independently of action.v1 and
// conversation.v1. It carries exactly two moves: a plugin-initiated run that
// starts a managed session in the plugin's one configured project, and a
// host-initiated completed turn. The plugin never names a directory: the
// approved project is the only one session.v1 can reach.
var SessionCapability = Capability{Name: "session", Version: Version{Major: 1}}

// ProjectSessionCapability adds owner-local project selection and usage replies.
var ProjectSessionCapability = Capability{Name: "session", Version: Version{Major: 1, Minor: 1}}
var PluginSessionCapability = Capability{Name: "session", Version: Version{Major: 1, Minor: 2}}

// ArchivedSessionCapability adds the archived run parameter.
var ArchivedSessionCapability = Capability{Name: "session", Version: Version{Major: 1, Minor: 3}}

// ReadOnlySessionCapability permits file inspection of prepared workspace source.
var ReadOnlySessionCapability = Capability{Name: "session", Version: Version{Major: 1, Minor: 4}}

// AssociatedSessionCapability adds display-only project attribution for private workspaces.
var AssociatedSessionCapability = Capability{Name: "session", Version: Version{Major: 1, Minor: 6}}

// ChildSessionCapability attaches a restricted run to a prior plugin run.
var ChildSessionCapability = Capability{Name: "session", Version: Version{Major: 1, Minor: 9}}

const SessionProjectGrant = "session.project"
const SessionPluginGrant = "session.plugin"
const SessionSourceGrant = "session.source"
const SessionAssociateGrant = "session.associate"

const (
	// SessionRunMethod routes the plugin-initiated run request. It is the
	// plugin-to-host call method.
	SessionRunMethod = "run"
	// SessionCompletedMethod is the host-to-plugin call method carrying one
	// completed assistant turn.
	SessionCompletedMethod = "completed"
	// SessionRunGrant authorizes starting and driving a session in the
	// plugin's one configured project. It is the only session grant in v1.
	SessionRunGrant = "session.run"
	// SessionProjectSetting names the required setting holding that one
	// project — the same key conversation.v1 uses, so one approved
	// configuration serves both capabilities.
	SessionProjectSetting = "project"
	// SessionMaxPromptBytes bounds the run prompt well below the envelope
	// limit, leaving room for the surrounding frame.
	SessionMaxPromptBytes = 64 << 10
	// SessionMaxTextBytes is an upper bound on completed text. The encoded call,
	// including JSON escaping and envelope metadata, must fit MaxMessageBytes.
	SessionMaxTextBytes = MaxMessageBytes
)

// SessionRunParams are the closed parameters of a run: the prompt plus the
// three selections the host passes through to the session, and an optional
// subpath of the approved project. There is no directory parameter: the
// approved project is always the base, and a subpath can only reach inside it.
type SessionRunParams struct {
	ProjectID string `json:"projectId,omitempty"`
	// ParentRun references a successful session.run operation from this plugin.
	ParentRun string `json:"parentRun,omitempty"`
	// AssociatedProjectID groups a private workspace directory under an owner-local
	// project without changing the execution directory or permissions. Requires 1.6.
	AssociatedProjectID string        `json:"associatedProjectId,omitempty"`
	WorkspaceID         string        `json:"workspaceId,omitempty"`
	NoTools             bool          `json:"noTools,omitempty"`
	Tools               *SessionTools `json:"tools,omitempty"`
	ReadOnly            bool          `json:"readOnly,omitempty"`
	Prompt              string        `json:"prompt"`
	Agent               string        `json:"agent,omitempty"`
	Model               string        `json:"model,omitempty"`
	PermissionProfile   string        `json:"permissionProfile,omitempty"`
	Subpath             string        `json:"subpath,omitempty"`
	Stream              bool          `json:"stream,omitempty"` // opt into previews for this request (1.8)
	// Archived creates the session already archived, for background runs
	// that should stay out of the sidebar.
	Archived bool `json:"archived,omitempty"`
	// Worktree runs a project session on a branch checkout (1.10).
	Worktree *SessionWorktree `json:"worktree,omitempty"`
	// PermissionRules are pinned verbatim before the prompt (1.10).
	PermissionRules []SessionPermissionRule `json:"permissionRules,omitempty"`
	// Reasoning is the model's reasoning effort level, for example "low" or
	// "high". Empty keeps the platform default. It requires Model (1.12).
	Reasoning string `json:"reasoning,omitempty"`
}

// SessionRunResult is returned as soon as the session exists and the prompt is
// queued; the turn itself completes later through the completed call.
type SessionRunResult struct {
	SessionID string `json:"sessionId"`
}

// SessionCompleted is one completed assistant turn, text only in v1, keyed by
// the session it came from.
type SessionCompleted struct {
	SessionID string        `json:"sessionId"`
	TurnID    string        `json:"turnId,omitempty"` // session 1.8, when available
	Text      string        `json:"text"`
	Usage     *SessionUsage `json:"usage,omitempty"`
	// Error is why the turn failed, one display line from the model provider or
	// runtime (1.11). Text then holds any partial reply and may be empty.
	Error string `json:"error,omitempty"`
}

// Validate requires a real prompt and host-passable selections. The prompt
// allows newlines and tabs, unlike validText, because prompts are multi-line;
// other control characters are rejected, as in conversation.v1.
func (p SessionRunParams) Validate() error {
	if p.validateManaged() != nil {
		return ErrInvalidMessage
	}
	if p.ParentRun != "" && (!validText(p.ParentRun) || len(p.ParentRun) > 128 || p.WorkspaceID == "") {
		return ErrInvalidMessage
	}
	if p.Reasoning != "" && (!validText(p.Reasoning) || p.Model == "") {
		return ErrInvalidMessage
	}
	if p.Tools != nil && (p.Tools.Validate() != nil || p.WorkspaceID == "" || p.NoTools || p.ReadOnly || p.Subpath != "" || p.Agent != "" || p.PermissionProfile != "") {
		return ErrInvalidMessage
	}
	if p.AssociatedProjectID != "" && (p.WorkspaceID == "" || !actionID.MatchString(p.AssociatedProjectID)) {
		return ErrInvalidMessage
	}
	if p.ReadOnly && (p.WorkspaceID == "" || p.NoTools || p.Subpath == "" || p.PermissionProfile != "" || p.Agent != "") {
		return ErrInvalidMessage
	}
	if p.WorkspaceID != "" && (!actionID.MatchString(p.WorkspaceID) || p.ProjectID != "" || (!p.ReadOnly && p.Tools == nil && (!p.NoTools || p.Subpath != ""))) {
		return ErrInvalidMessage
	}
	if p.ProjectID != "" && !actionID.MatchString(p.ProjectID) {
		return ErrInvalidMessage
	}
	if p.Prompt == "" || len(p.Prompt) > SessionMaxPromptBytes || !utf8.ValidString(p.Prompt) || strings.TrimSpace(p.Prompt) == "" ||
		strings.ContainsFunc(p.Prompt, func(r rune) bool {
			return r != '\n' && r != '\r' && r != '\t' && (r < 0x20 || r == 0x7f)
		}) {
		return ErrInvalidMessage
	}
	if (p.Agent != "" && !validText(p.Agent)) || (p.Model != "" && !validText(p.Model)) ||
		(p.PermissionProfile != "" && !ValidPermissionProfileName(p.PermissionProfile)) {
		return ErrInvalidMessage
	}
	return nil
}

// ValidPermissionProfileName is shared by profile mutations and run consumers.
func ValidPermissionProfileName(name string) bool { return validText(name) }

func (c SessionCompleted) Validate() error {
	if !validText(c.SessionID) || c.TurnID != "" && !validText(c.TurnID) || len(c.Text) > SessionMaxTextBytes ||
		c.Error != "" && !validSessionLine(c.Error, SessionMaxErrorBytes) ||
		(c.Text != "" || c.Error == "") && !validSessionReplyText(c.Text) ||
		c.Usage != nil && c.Usage.Validate() != nil {
		return ErrInvalidMessage
	}
	return nil
}

// DecodeSessionRunParams rejects unknown fields so a later minor cannot smuggle
// unvalidated content past this contract, exactly as the message decoder does.
func DecodeSessionRunParams(data json.RawMessage) (SessionRunParams, error) {
	if len(data) > MaxMessageBytes || checkJSON(data) != nil {
		return SessionRunParams{}, ErrInvalidMessage
	}
	var p SessionRunParams
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if d.Decode(&p) != nil || d.Decode(new(any)) != io.EOF {
		return SessionRunParams{}, ErrInvalidMessage
	}
	return p, p.Validate()
}

func hasSession(caps []Capability) bool {
	return slices.ContainsFunc(caps, func(c Capability) bool {
		return c.Name == SessionCapability.Name && c.Version.Major == SessionCapability.Version.Major
	})
}

// validateSession enforces the capability's declaration contract, mirroring
// validateConversation: a session plugin must run at owner scope, request the
// run grant, and declare the single required, non-secret project setting the
// user approves in Settings.
func (d Description) validateSession() error {
	if !hasSession(d.Capabilities) {
		return nil
	}
	// Sessions drive the machine the plugin is installed on with that
	// machine's approval state; a hub or global scope would let a second
	// machine start turns through a project it never approved.
	if d.Scope != ScopeOwner {
		return ErrInvalidMessage
	}
	if !slices.Contains(d.RequestedGrants, SessionRunGrant) {
		return ErrInvalidMessage
	}
	if d.validateManagedGrants() != nil {
		return ErrInvalidMessage
	}
	if slices.Contains(d.RequestedGrants, SessionToolsGrant) && (!slices.Contains(d.RequestedGrants, SessionPluginGrant) || !slices.ContainsFunc(d.Capabilities, func(c Capability) bool { return c.Name == "session" && c.Version.Major == 1 && c.Version.Minor >= 7 })) {
		return ErrInvalidMessage
	}
	if slices.Contains(d.RequestedGrants, SessionAssociateGrant) &&
		(!slices.Contains(d.RequestedGrants, SessionPluginGrant) || !slices.ContainsFunc(d.Capabilities, func(c Capability) bool {
			return c.Name == "session" && c.Version.Major == 1 && c.Version.Minor >= 6
		})) {
		return ErrInvalidMessage
	}
	if slices.Contains(d.RequestedGrants, SessionSendGrant) && !slices.ContainsFunc(d.Capabilities, func(c Capability) bool { return c.Name == "session" && c.Version.Major == 1 && c.Version.Minor >= 5 }) {
		return ErrInvalidMessage
	}
	if slices.Contains(d.RequestedGrants, SessionSourceGrant) &&
		(!slices.Contains(d.RequestedGrants, SessionPluginGrant) || !slices.ContainsFunc(d.Capabilities, func(c Capability) bool {
			return c.Name == "session" && c.Version.Major == 1 && c.Version.Minor >= 4
		})) {
		return ErrInvalidMessage
	}
	if slices.Contains(d.RequestedGrants, SessionPluginGrant) {
		if slices.ContainsFunc(d.Capabilities, func(c Capability) bool { return c.Name == "session" && c.Version.Major == 1 && c.Version.Minor >= 2 }) {
			return nil
		}
		return ErrInvalidMessage
	}
	if projectSessionDeclared(d) && slices.Contains(d.RequestedGrants, SessionProjectGrant) {
		return nil
	}
	for _, s := range d.Settings {
		if s.Key != SessionProjectSetting {
			continue
		}
		if s.Type != "string" || !s.Required || s.Secret || s.List {
			return ErrInvalidMessage
		}
		return nil
	}
	return ErrInvalidMessage
}

// SessionDirectoryFor resolves the session's directory: always the approved
// project, optionally joined with a relative subpath inside it. Traversal and
// absolute subpaths fail closed; the caller-supplied string can never name a
// directory outside the approved project.
func SessionDirectoryFor(project, subpath string) (string, bool) {
	dir := filepath.Clean(project)
	if subpath == "" {
		return dir, true
	}
	if filepath.IsAbs(subpath) || strings.HasPrefix(subpath, "/") || strings.HasPrefix(subpath, `\`) {
		return "", false
	}
	cleaned := path.Clean(filepath.ToSlash(subpath))
	if slices.Contains(strings.Split(strings.ReplaceAll(subpath, `\`, "/"), "/"), "..") || strings.Contains(subpath, `\`) || strings.Contains(subpath, ":") {
		return "", false
	}
	joined, ok := withinDirectory(dir, filepath.FromSlash(cleaned))
	if !ok {
		return "", false
	}
	return joined, true
}

// withinDirectory is the belt-and-braces containment proof: joining a cleaned
// relative path cannot escape, and this re-checks the result instead of
// trusting that reasoning.
func withinDirectory(dir, rel string) (string, bool) {
	if rel == "." {
		return dir, true
	}
	joined := filepath.Join(dir, rel)
	return joined, joined == dir || strings.HasPrefix(joined, dir+string(filepath.Separator))
}
