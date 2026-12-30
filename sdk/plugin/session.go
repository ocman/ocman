package plugin

import (
	"context"
	"encoding/json"
	"time"

	"github.com/ocman/ocman/sdk/protocol"
)

// Aliases and constants for session.v1, versioned independently of action.v1
// and conversation.v1.
type (
	SessionRunParams  = protocol.SessionRunParams
	SessionSendParams = protocol.SessionSendParams
	SessionRunResult  = protocol.SessionRunResult
	SessionCompleted  = protocol.SessionCompleted
	SessionPartial    = protocol.SessionPartial
	SessionActivity   = protocol.SessionActivity
	SessionUsage      = protocol.SessionUsage
	SessionTools      = protocol.SessionTools
	SessionTool       = protocol.SessionTool
	SessionToolCall   = protocol.SessionToolCall
)

const (
	SessionRunGrant        = protocol.SessionRunGrant
	SessionProjectGrant    = protocol.SessionProjectGrant
	SessionPluginGrant     = protocol.SessionPluginGrant
	SessionSourceGrant     = protocol.SessionSourceGrant
	SessionAssociateGrant  = protocol.SessionAssociateGrant
	SessionSendGrant       = protocol.SessionSendGrant
	SessionToolsGrant      = protocol.SessionToolsGrant
	SessionToolMethod      = protocol.SessionToolMethod
	SessionSendMethod      = protocol.SessionSendMethod
	SessionProjectSetting  = protocol.SessionProjectSetting
	SessionRunMethod       = protocol.SessionRunMethod
	SessionCompletedMethod = protocol.SessionCompletedMethod
	SessionPartialMethod   = protocol.SessionPartialMethod
	SessionActivityMethod  = protocol.SessionActivityMethod

	SessionActivityRunning = protocol.SessionActivityRunning
	SessionActivityDone    = protocol.SessionActivityDone
	SessionActivityFailed  = protocol.SessionActivityFailed
)

// SessionCapability is session.v1.
var SessionCapability = protocol.SessionCapability

var ProjectSessionCapability = protocol.ProjectSessionCapability
var PluginSessionCapability = protocol.PluginSessionCapability
var ArchivedSessionCapability = protocol.ArchivedSessionCapability
var ReadOnlySessionCapability = protocol.ReadOnlySessionCapability
var FollowupSessionCapability = protocol.FollowupSessionCapability
var AssociatedSessionCapability = protocol.AssociatedSessionCapability

var ToolSessionCapability = protocol.ToolSessionCapability
var StreamingSessionCapability = protocol.StreamingSessionCapability
var ChildSessionCapability = protocol.ChildSessionCapability

// ReasoningSessionCapability lets a run choose the model's reasoning effort.
var ReasoningSessionCapability = protocol.ReasoningSessionCapability
var ErrorSessionCapability = protocol.ErrorSessionCapability

// ActivitySessionCapability adds reports of the tools a streamed turn uses.
var ActivitySessionCapability = protocol.ActivitySessionCapability

// NewSessionRun builds a validated plugin to host call asking the host to
// start a session in the plugin's one approved project. Validating here keeps
// an unvalidated payload from reaching the wire and failing the whole stream.
// The plugin never names a directory. Call.Version marks the minimum needed by
// these parameters; RunWithRequests selects the negotiated version at admission.
func NewSessionRun(operationID string, params SessionRunParams) (Call, error) {
	if err := params.Validate(); err != nil {
		return Call{}, err
	}
	data, err := json.Marshal(params)
	if err != nil {
		return Call{}, err
	}
	call := Call{ID: 1, OperationID: operationID, Capability: SessionCapability.Name, Version: SessionCapability.Version,
		Method: SessionRunMethod, DeadlineUnixMS: time.Now().Add(protocol.SessionRunTimeout).UnixMilli(), Params: data}
	if params.ProjectID != "" || params.NoTools {
		call.Version = ProjectSessionCapability.Version
	}
	if params.WorkspaceID != "" {
		call.Version = PluginSessionCapability.Version
	}
	if params.Archived {
		call.Version = ArchivedSessionCapability.Version
	}
	if params.ReadOnly {
		call.Version = ReadOnlySessionCapability.Version
	}
	if params.AssociatedProjectID != "" {
		call.Version = AssociatedSessionCapability.Version
	}
	if params.Tools != nil {
		call.Version = ToolSessionCapability.Version
	}
	if params.ParentRun != "" {
		call.Version = ChildSessionCapability.Version
	}
	if params.Worktree != nil || len(params.PermissionRules) > 0 {
		call.Version = ManagedSessionCapability.Version
	}
	if params.Reasoning != "" {
		call.Version = ReasoningSessionCapability.Version
	}
	if err := (Envelope{Type: TypeCall, Call: &call}).Validate(); err != nil {
		return Call{}, err
	}
	return call, nil
}

// SessionHandler serves unary session.v1 completed calls. The host owns
// enablement, grants and the approved project; this adapter only checks the
// frame and hands over a validated completion.
//
// The operation id is passed through because the host's delivery is
// at-least-once: it is stable across retries of the same completed turn, so a
// connector can recognize a repeat and act on the turn only once.
//
// A plugin that declares ErrorSessionCapability must check c.Error first: it
// is set when the turn failed, and c.Text is then partial or empty.
func SessionHandler(completed func(ctx context.Context, operationID string, c SessionCompleted) error) Handler {
	return func(ctx context.Context, call Call, _ func(json.RawMessage) error) (json.RawMessage, error) {
		if completed == nil {
			return nil, Failure(ErrorInternal)
		}
		if call.Capability != SessionCapability.Name || call.Version.Major != SessionCapability.Version.Major || call.Method != SessionCompletedMethod {
			return nil, Failure(ErrorNotFound)
		}
		var c SessionCompleted
		if json.Unmarshal(call.Params, &c) != nil || c.Validate() != nil {
			return nil, Failure(ErrorInvalidArgument)
		}
		if err := completed(ctx, call.OperationID, c); err != nil {
			return nil, err
		}
		return json.RawMessage(`{}`), nil
	}
}
