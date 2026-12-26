package protocol

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// ManagedSessionCapability adds branch worktrees, per-run permission rules and
// control of the runs a plugin started. It is the newest session minor.
var ManagedSessionCapability = Capability{Name: "session", Version: Version{Major: 1, Minor: 10}}

const (
	// SessionWorktreeGrant lets a project run work in an ocman worktree.
	SessionWorktreeGrant = "session.worktree"
	// SessionRulesGrant lets a project run pin its own permission rules.
	SessionRulesGrant = "session.rules"
	// SessionControlGrant lets a plugin read the state of its runs and abort them.
	SessionControlGrant = "session.control"
	// SessionPermissionsGrant lets a plugin read and answer its runs' pending
	// permission prompts. It extends SessionControlGrant.
	SessionPermissionsGrant = "session.permissions"

	SessionStatusMethod  = "status"
	SessionAbortMethod   = "abort"
	SessionRespondMethod = "respond"

	// SessionControlTimeout bounds one status, abort or respond call.
	SessionControlTimeout = 30 * time.Second

	SessionMaxRules     = 200
	SessionMaxRuleBytes = 4096
	sessionMaxRefBytes  = 244
)

// latestSessionMinor bounds the session versions this SDK accepts.
var latestSessionMinor = ManagedSessionCapability.Version.Minor

var sessionManagedGrants = []string{SessionWorktreeGrant, SessionRulesGrant, SessionControlGrant, SessionPermissionsGrant}

// SessionWorktree selects a branch of the run's project. The host chooses the
// checkout's path, reusing the branch's existing worktree when it has one.
type SessionWorktree struct {
	Branch string `json:"branch"`
	// BaseRef is where a new branch starts; empty uses the project's default.
	// An existing branch keeps its own history.
	BaseRef string `json:"baseRef,omitempty"`
	// MustCreate refuses an existing branch with a conflict instead of using it.
	MustCreate bool `json:"mustCreate,omitempty"`
}

func (w SessionWorktree) Validate() error {
	if !validSessionRef(w.Branch) || w.BaseRef != "" && !validSessionRef(w.BaseRef) {
		return ErrInvalidMessage
	}
	return nil
}

// validSessionRef keeps a name out of git's option parsing. Git remains the
// authority on which names are well formed.
func validSessionRef(ref string) bool {
	return validSessionLine(ref, sessionMaxRefBytes) && !strings.HasPrefix(ref, "-") && !strings.ContainsFunc(ref, unicode.IsSpace)
}

func validSessionLine(s string, limit int) bool {
	return s != "" && len(s) <= limit && utf8.ValidString(s) && strings.TrimSpace(s) == s && !strings.ContainsFunc(s, unicode.IsControl)
}

// SessionPermissionRule is one pinned rule. Later rules override earlier ones.
type SessionPermissionRule struct {
	Permission string `json:"permission"`
	Pattern    string `json:"pattern"`
	Action     string `json:"action"` // "allow", "ask" or "deny"
}

func (r SessionPermissionRule) Validate() error {
	if !validText(r.Permission) || !validSessionLine(r.Pattern, SessionMaxRuleBytes) || !slices.Contains([]string{"allow", "ask", "deny"}, r.Action) {
		return ErrInvalidMessage
	}
	return nil
}

func (p SessionRunParams) managed() bool { return p.Worktree != nil || len(p.PermissionRules) > 0 }

// validateManaged keeps both options to project runs: private workspaces have
// their own fixed policy, which plugin rules must not widen.
func (p SessionRunParams) validateManaged() error {
	if !p.managed() {
		return nil
	}
	if p.WorkspaceID != "" || len(p.PermissionRules) > SessionMaxRules {
		return ErrInvalidMessage
	}
	if p.Worktree != nil && (p.Subpath != "" || p.Worktree.Validate() != nil) {
		return ErrInvalidMessage
	}
	if len(p.PermissionRules) > 0 && (p.NoTools || p.PermissionProfile != "") {
		return ErrInvalidMessage
	}
	for _, rule := range p.PermissionRules {
		if rule.Validate() != nil {
			return ErrInvalidMessage
		}
	}
	return nil
}

func managedRunAllowed(d Description, grants []string, p SessionRunParams) error {
	if p.Worktree != nil {
		if err := managedGrantAllowed(d, grants, SessionWorktreeGrant); err != nil {
			return err
		}
	}
	if len(p.PermissionRules) > 0 {
		return managedGrantAllowed(d, grants, SessionRulesGrant)
	}
	return nil
}

func managedGrantAllowed(d Description, grants []string, grant string) error {
	if sessionVersion(d).Minor < ManagedSessionCapability.Version.Minor || !slices.Contains(d.RequestedGrants, grant) || !slices.Contains(grants, grant) {
		return &WireError{Category: ErrorPermissionDenied}
	}
	return nil
}

// validateManagedGrants checks the declaration of the minor 10 grants.
func (d Description) validateManagedGrants() error {
	requested := func(grant string) bool { return slices.Contains(d.RequestedGrants, grant) }
	if slices.ContainsFunc(sessionManagedGrants, requested) && sessionVersion(d).Minor < ManagedSessionCapability.Version.Minor {
		return ErrInvalidMessage
	}
	if requested(SessionPermissionsGrant) && !requested(SessionControlGrant) {
		return ErrInvalidMessage
	}
	return nil
}

// SessionControlParams names one of the plugin's own runs by the operation ID
// of its run call. PermissionID and Reply belong to respond only.
type SessionControlParams struct {
	Run          string `json:"run"`
	PermissionID string `json:"permissionId,omitempty"`
	// Reply is "once" or "reject". A standing approval stays with the user.
	Reply string `json:"reply,omitempty"`
}

func (p SessionControlParams) Validate(method string) error {
	if !validText(p.Run) {
		return ErrInvalidMessage
	}
	switch method {
	case SessionStatusMethod, SessionAbortMethod:
		if p.PermissionID == "" && p.Reply == "" {
			return nil
		}
	case SessionRespondMethod:
		if validText(p.PermissionID) && (p.Reply == "once" || p.Reply == "reject") {
			return nil
		}
	}
	return ErrInvalidMessage
}

// SessionStatus is a snapshot of one run's session.
type SessionStatus struct {
	SessionID string `json:"sessionId"`
	// Directory is the session's checkout, such as its worktree.
	Directory string `json:"directory"`
	// State is "busy", "limited", "idle", "error" or "interrupted".
	State string `json:"state"`
	// UpdatedAt is the last change of the session or a direct subagent.
	UpdatedAt int64 `json:"updatedAtUnixMs"`
	// NeedsUser reports a pending permission prompt or question.
	NeedsUser bool `json:"needsUser"`
	// Permissions is only sent with the session.permissions grant.
	Permissions []SessionPermission `json:"permissions,omitempty"`
}

// SessionPermission is one pending permission prompt.
type SessionPermission struct {
	ID         string   `json:"id"`
	Permission string   `json:"permission"`
	Patterns   []string `json:"patterns,omitempty"`
}

// SessionControl is the host side of status, abort and respond. The host must
// prove that the run belongs to the plugin before it touches the session.
type SessionControl interface {
	Status(ctx context.Context, pluginID, run string) (SessionStatus, error)
	Abort(ctx context.Context, pluginID, run string) error
	Respond(ctx context.Context, pluginID, run, permissionID, reply string) error
}

// IsSessionControl reports whether a call belongs to SessionBroker.Control.
func IsSessionControl(c Call) bool {
	return c.Capability == SessionCapability.Name && slices.Contains([]string{SessionStatusMethod, SessionAbortMethod, SessionRespondMethod}, c.Method)
}

// Control admits status, abort and respond. The result is a SessionStatus for
// status and an empty object otherwise.
func (b *SessionBroker) Control(ctx context.Context, pluginID string, call Call) (any, error) {
	if !IsSessionControl(call) || call.Version.Major != 1 || call.Version.Minor < ManagedSessionCapability.Version.Minor || call.Version.Minor > latestSessionMinor {
		return nil, &WireError{Category: ErrorNotFound}
	}
	var params SessionControlParams
	d := json.NewDecoder(bytes.NewReader(call.Params))
	d.DisallowUnknownFields()
	if !validText(call.OperationID) || len(call.Params) > MaxMessageBytes || checkJSON(call.Params) != nil || d.Decode(&params) != nil || d.Decode(new(any)) != io.EOF || params.Validate(call.Method) != nil {
		return nil, &WireError{Category: ErrorInvalidArgument}
	}
	ctx, cancel := context.WithTimeout(ctx, SessionControlTimeout)
	defer cancel()
	var showPermissions bool
	admit := func() error {
		return b.authorize(ctx, pluginID, func(d Description, grants []string, _ Config) error {
			if err := SessionAllowed(d, grants); err != nil {
				return err
			}
			if err := managedGrantAllowed(d, grants, SessionControlGrant); err != nil {
				return err
			}
			err := managedGrantAllowed(d, grants, SessionPermissionsGrant)
			showPermissions = err == nil
			if call.Method == SessionRespondMethod {
				return err
			}
			return nil
		})
	}
	if err := admit(); err != nil {
		return nil, err
	}
	if b.Controls == nil {
		return nil, ErrUnavailable
	}
	switch call.Method {
	case SessionAbortMethod:
		return struct{}{}, b.Controls.Abort(ctx, pluginID, params.Run)
	case SessionRespondMethod:
		return struct{}{}, b.Controls.Respond(ctx, pluginID, params.Run, params.PermissionID, params.Reply)
	}
	status, err := b.Controls.Status(ctx, pluginID, params.Run)
	if err != nil {
		return nil, err
	}
	// Grants may have been revoked while the host read the session.
	if err := admit(); err != nil {
		return nil, err
	}
	if !showPermissions {
		status.Permissions = nil
	}
	return status, nil
}
