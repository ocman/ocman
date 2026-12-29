package plugin

import (
	"encoding/json"

	"github.com/ocman/ocman/sdk/protocol"
)

func sessionStopVersion(call Call, stream *Stream) (Call, bool) {
	n, ready := stream.Negotiation()
	if ready && call.Version == ToolSessionCapability.Version {
		for _, c := range n.Capabilities {
			if c.Name == "session" && c.Version.Major == 1 && c.Version.Minor >= 7 {
				call.Version = c.Version
				return call, false
			}
		}
	}
	return call, true
}

// sessionRequestVersion uses the exact negotiated wire version, regardless of
// a constructor's minimum version. Reject unsupported execution options
// locally. Streaming is only a delivery preference and can fall back safely.
func sessionRequestVersion(call Call, stream *Stream) (Call, bool) {
	if call.Capability == MicrophoneCapability.Name {
		return microphoneRequestVersion(call, stream)
	}
	if call.Capability == SessionCapability.Name && call.Method == "stop" {
		return sessionStopVersion(call, stream)
	}
	if protocol.IsSessionControl(call) {
		return sessionControlVersion(call, stream)
	}
	if call.Capability == SessionCapability.Name && call.Method == SessionSendMethod {
		var params SessionSendParams
		n, ready := stream.Negotiation()
		if call.Version != FollowupSessionCapability.Version || json.Unmarshal(call.Params, &params) != nil || params.Validate() != nil {
			return call, true
		}
		if ready {
			for _, c := range n.Capabilities {
				if c.Name == SessionCapability.Name && c.Version.Major == 1 && c.Version.Minor >= 5 {
					call.Version = c.Version
					if params.Stream && c.Version.Minor < StreamingSessionCapability.Version.Minor {
						params.Stream = false
						call.Params, _ = json.Marshal(params)
					}
					return call, false
				}
			}
		}
		return call, true
	}
	if call.Capability != SessionCapability.Name || call.Method != SessionRunMethod || call.Version.Major != 1 || call.Version.Minor > protocol.LatestSessionCapability.Version.Minor {
		return call, false
	}
	n, ready := stream.Negotiation()
	if !ready {
		return call, false
	}
	for _, capability := range n.Capabilities {
		if capability.Name != SessionCapability.Name || capability.Version.Major != 1 {
			continue
		}
		var params SessionRunParams
		if json.Unmarshal(call.Params, &params) != nil || params.Validate() != nil {
			return call, false
		}
		if capability.Version.Minor < 1 && (params.ProjectID != "" || params.NoTools) {
			return call, true
		}
		if capability.Version.Minor < 2 && params.WorkspaceID != "" {
			return call, true
		}
		if capability.Version.Minor < 3 && params.Archived {
			return call, true
		}
		if capability.Version.Minor < 4 && params.ReadOnly {
			return call, true
		}
		if capability.Version.Minor < 6 && params.AssociatedProjectID != "" {
			return call, true
		}
		if capability.Version.Minor < 7 && params.Tools != nil {
			return call, true
		}
		if capability.Version.Minor < ChildSessionCapability.Version.Minor && params.ParentRun != "" {
			return call, true
		}
		if capability.Version.Minor < ManagedSessionCapability.Version.Minor && (params.Worktree != nil || len(params.PermissionRules) > 0) {
			return call, true
		}
		if capability.Version.Minor < ReasoningSessionCapability.Version.Minor && params.Reasoning != "" {
			return call, true
		}
		if params.Stream && capability.Version.Minor < StreamingSessionCapability.Version.Minor {
			params.Stream = false
			call.Params, _ = json.Marshal(params)
		}
		call.Version = capability.Version
		break
	}
	return call, false
}
