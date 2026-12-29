package protocol

import (
	"context"
	"encoding/json"
	"io"
	"math"
	"slices"
	"time"
)

const (
	// SessionRunTimeout bounds a run, which may have to launch the project's
	// opencode instance before the first prompt.
	SessionRunTimeout = 2 * time.Minute
	// SessionCompletedTimeout bounds one outbound completed call, which must
	// not hold a plugin concurrency slot for long.
	SessionCompletedTimeout = 30 * time.Second
)

// SessionAuthorization must read current enablement, grants and the one
// configured project in the same critical section as revocation, exactly like
// ConversationAuthorization. Work already admitted cannot be recalled on
// revocation.
type SessionAuthorization func(ctx context.Context, pluginID string, use func(Description, []string, Config) error) error

// SessionStart starts a turn in the approved project: it creates the session
// with the profile's pinned rules, queues the prompt, and returns the session
// id immediately — completion arrives later through the outbox. dir is derived
// from the approved project (and a contained subpath); a plugin never names it.
type SessionStart func(ctx context.Context, pluginID string, config Config, params SessionRunParams, directory, operationID string) (string, error)

// SessionBroker is the only way a session plugin reaches a session, and the
// only way a completed turn reaches a plugin. It holds no state: a run either
// authorizes into the configured project or is denied.
type SessionBroker struct {
	ResolveProject   func(context.Context, string) (string, error)
	ResolveWorkspace func(context.Context, string, string) (string, error)
	Continue         func(context.Context, string, SessionSendParams, string) (string, error)
	StopTools        func(context.Context, string, string) error
	Controls         SessionControl
	authorize        SessionAuthorization
	start            SessionStart
	call             ActionCall
}

func NewSessionBroker(authorize SessionAuthorization, start SessionStart, call ActionCall) *SessionBroker {
	return &SessionBroker{authorize: authorize, start: start, call: call}
}

// SessionAllowed fails closed on an undeclared capability or a missing grant,
// so an enabled plugin without the approved grant reaches nothing. It is
// exported so the host can ask the same question before it schedules delivery,
// rather than discovering the denial by attempting it.
func SessionAllowed(d Description, grants []string) error {
	if !hasSession(d.Capabilities) {
		return &WireError{Category: ErrorNotFound}
	}
	if !slices.Contains(grants, SessionRunGrant) {
		return &WireError{Category: ErrorPermissionDenied}
	}
	if slices.Contains(d.RequestedGrants, SessionPluginGrant) && !slices.Contains(grants, SessionPluginGrant) {
		return &WireError{Category: ErrorPermissionDenied}
	}
	if slices.Contains(d.RequestedGrants, SessionSourceGrant) && !slices.Contains(grants, SessionSourceGrant) {
		return &WireError{Category: ErrorPermissionDenied}
	}
	if projectSessionDeclared(d) && slices.Contains(d.RequestedGrants, SessionProjectGrant) && !slices.Contains(grants, SessionProjectGrant) {
		return &WireError{Category: ErrorPermissionDenied}
	}
	return nil
}

// Run admits a plugin-initiated run and starts the turn. The host's start hook
// runs outside the authorization critical section: it creates sessions and
// launches processes, which must not block plugin management. The subpath is
// resolved here, against the approved project, so a traversal or absolute path
// is denied before any host work. The returned session id is the plugin's first
// knowledge of the session, before any completed-turn delivery.
func (b *SessionBroker) Run(ctx context.Context, pluginID string, call Call) (SessionRunResult, error) {
	if err := ctx.Err(); err != nil {
		return SessionRunResult{}, err
	}
	if call.Method == SessionSendMethod {
		return b.send(ctx, pluginID, call)
	}
	if call.Method == SessionStopMethod {
		return b.stopTools(ctx, pluginID, call)
	}
	if call.Capability != SessionCapability.Name || call.Version.Major != 1 || call.Version.Minor > LatestSessionCapability.Version.Minor || call.Method != SessionRunMethod {
		return SessionRunResult{}, &WireError{Category: ErrorNotFound}
	}
	if !validText(call.OperationID) {
		return SessionRunResult{}, &WireError{Category: ErrorInvalidArgument}
	}
	params, err := DecodeSessionRunParams(call.Params)
	if params.ParentRun != "" && call.Version.Minor < ChildSessionCapability.Version.Minor {
		return SessionRunResult{}, &WireError{Category: ErrorInvalidArgument}
	}
	if params.Reasoning != "" && call.Version.Minor < ReasoningSessionCapability.Version.Minor {
		return SessionRunResult{}, &WireError{Category: ErrorInvalidArgument}
	}
	if params.managed() && call.Version.Minor < ManagedSessionCapability.Version.Minor {
		return SessionRunResult{}, &WireError{Category: ErrorInvalidArgument}
	}
	if params.Stream && call.Version.Minor < StreamingSessionCapability.Version.Minor {
		return SessionRunResult{}, &WireError{Category: ErrorInvalidArgument}
	}
	if err != nil || params.Tools != nil && call.Version.Minor < 7 || params.Archived && call.Version.Minor < ArchivedSessionCapability.Version.Minor || params.ReadOnly && call.Version.Minor < ReadOnlySessionCapability.Version.Minor || params.AssociatedProjectID != "" && call.Version.Minor < AssociatedSessionCapability.Version.Minor {
		return SessionRunResult{}, &WireError{Category: ErrorInvalidArgument}
	}
	ctx, cancel := context.WithTimeout(ctx, SessionRunTimeout)
	defer cancel()
	var config Config
	var directory string
	if err := b.authorize(ctx, pluginID, func(d Description, grants []string, admitted Config) error {
		if err := SessionAllowed(d, grants); err != nil {
			return err
		}
		if params.ParentRun != "" && sessionVersion(d).Minor < ChildSessionCapability.Version.Minor {
			return &WireError{Category: ErrorPermissionDenied}
		}
		if err := managedRunAllowed(d, grants, params); err != nil {
			return err
		}
		if slices.Contains(d.RequestedGrants, SessionPluginGrant) && !slices.Contains(d.RequestedGrants, SessionProjectGrant) && params.WorkspaceID == "" {
			return &WireError{Category: ErrorPermissionDenied}
		}
		var err error
		if params.WorkspaceID != "" {
			admitted, err = b.workspace(ctx, pluginID, d, grants, admitted, params, call.Version)
		} else {
			admitted, err = b.project(ctx, d, grants, admitted, params, call.Version)
		}
		if err != nil {
			return err
		}
		if admitted.Project == "" {
			return &WireError{Category: ErrorPermissionDenied}
		}
		resolved, ok := SessionDirectoryFor(admitted.Project, params.Subpath)
		if !ok {
			return &WireError{Category: ErrorPermissionDenied}
		}
		config, directory = admitted, resolved
		return nil
	}); err != nil {
		return SessionRunResult{}, err
	}
	sessionID, err := b.start(ctx, pluginID, config, params, directory, call.OperationID)
	if err != nil {
		return SessionRunResult{}, err
	}
	if sessionID == "" {
		return SessionRunResult{}, ErrInvalidMessage
	}
	return SessionRunResult{SessionID: sessionID}, nil
}

// Completed delivers one completed assistant turn to the plugin that started
// the session. operationID is the host's idempotency key; the durable outbox
// row is this call's receipt, stable across retries, so a plugin can recognize
// a repeat. The plugin must acknowledge with an empty object.
func (b *SessionBroker) Completed(ctx context.Context, pluginID, operationID string, completion SessionCompleted) error {
	if completion.Validate() != nil || !validText(operationID) {
		return &WireError{Category: ErrorInvalidArgument}
	}
	ctx, cancel := context.WithTimeout(ctx, SessionCompletedTimeout)
	defer cancel()
	value, err := unaryCall(ctx, b.authorize, func(ctx context.Context, id string, call Call) (<-chan Reply, error) {
		legacy := completion
		if call.Version.Minor < StreamingSessionCapability.Version.Minor {
			legacy.TurnID = ""
		}
		if call.Version.Minor < ErrorSessionCapability.Version.Minor {
			if completion.Text == "" {
				return nil, &WireError{Category: ErrorNotFound}
			}
			legacy.Error = ""
		}
		if legacy != completion {
			call.Params, _ = json.Marshal(legacy) // validated above
		}
		// Reserve the largest request ID before dispatch. JSON escaping can make
		// even text below the raw byte bound exceed the transport's frame limit.
		frame := call
		frame.ID = math.MaxUint64
		if err := NewEncoder(io.Discard).Encode(Envelope{Type: TypeCall, Call: &frame}); err != nil {
			return nil, &WireError{Category: ErrorInvalidArgument}
		}
		return b.call(ctx, id, call)
	}, pluginID, SessionAllowed, completion, func(d Description) Call {
		return Call{
			OperationID: operationID, Capability: SessionCapability.Name, Version: sessionVersion(d),
			Method: SessionCompletedMethod,
		}
	})
	return sessionAck(value, err)
}
