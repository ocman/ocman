package plugin

import (
	"encoding/json"
	"time"

	"github.com/ocman/ocman/sdk/protocol"
)

// Aliases for session 1.10: worktree runs, per-run rules and run control.
type (
	SessionWorktree       = protocol.SessionWorktree
	SessionPermissionRule = protocol.SessionPermissionRule
	SessionControlParams  = protocol.SessionControlParams
	SessionStatus         = protocol.SessionStatus
	SessionPermission     = protocol.SessionPermission
)

const (
	SessionWorktreeGrant    = protocol.SessionWorktreeGrant
	SessionRulesGrant       = protocol.SessionRulesGrant
	SessionControlGrant     = protocol.SessionControlGrant
	SessionPermissionsGrant = protocol.SessionPermissionsGrant
	SessionStatusMethod     = protocol.SessionStatusMethod
	SessionAbortMethod      = protocol.SessionAbortMethod
	SessionRespondMethod    = protocol.SessionRespondMethod
)

var ManagedSessionCapability = protocol.ManagedSessionCapability

// NewSessionStatus asks for a snapshot of a run this plugin started. run is the
// operation ID of that run call. The result value is a SessionStatus.
func NewSessionStatus(operationID, run string) (Call, error) {
	return newSessionControl(operationID, SessionStatusMethod, SessionControlParams{Run: run})
}

// NewSessionAbort stops the current turn of a run this plugin started.
func NewSessionAbort(operationID, run string) (Call, error) {
	return newSessionControl(operationID, SessionAbortMethod, SessionControlParams{Run: run})
}

// NewSessionRespond answers one pending permission prompt, listed by status,
// with "once" or "reject".
func NewSessionRespond(operationID, run, permissionID, reply string) (Call, error) {
	return newSessionControl(operationID, SessionRespondMethod, SessionControlParams{Run: run, PermissionID: permissionID, Reply: reply})
}

func newSessionControl(operationID, method string, params SessionControlParams) (Call, error) {
	if err := params.Validate(method); err != nil {
		return Call{}, err
	}
	data, err := json.Marshal(params)
	if err != nil {
		return Call{}, err
	}
	call := Call{ID: 1, OperationID: operationID, Capability: SessionCapability.Name, Version: ManagedSessionCapability.Version,
		Method: method, DeadlineUnixMS: time.Now().Add(protocol.SessionControlTimeout).UnixMilli(), Params: data}
	return call, (Envelope{Type: TypeCall, Call: &call}).Validate()
}

// sessionControlVersion refuses control calls on hosts older than 1.10.
func sessionControlVersion(call Call, stream *Stream) (Call, bool) {
	n, ready := stream.Negotiation()
	if !ready || call.Version != ManagedSessionCapability.Version {
		return call, true
	}
	for _, c := range n.Capabilities {
		if c.Name == SessionCapability.Name && c.Version.Major == 1 && c.Version.Minor >= ManagedSessionCapability.Version.Minor {
			call.Version = c.Version
			return call, false
		}
	}
	return call, true
}
