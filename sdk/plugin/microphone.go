package plugin

import (
	"encoding/json"
	"time"

	"github.com/ocman/ocman/sdk/protocol"
)

type (
	MicrophoneClaim  = protocol.MicrophoneClaim
	MicrophoneUse    = protocol.MicrophoneUse
	MicrophoneStatus = protocol.MicrophoneStatus
)

const (
	MicrophoneClaimGrant = protocol.MicrophoneClaimGrant
	MicrophoneReadGrant  = protocol.MicrophoneReadGrant

	MicrophoneViaBrowser = protocol.MicrophoneViaBrowser
	MicrophoneViaNative  = protocol.MicrophoneViaNative
	MicrophoneViaNone    = protocol.MicrophoneViaNone

	// MicrophoneClaimTTL is how long a claim lasts unless it is sent again.
	MicrophoneClaimTTL = protocol.MicrophoneClaimTTL

	microphoneStatusTimeout = 5 * time.Second
)

var MicrophoneCapability = protocol.MicrophoneCapability

// NewMicrophoneClaim builds an event that replaces the plugin's claim. Send it
// again within MicrophoneClaimTTL while the microphone stays open, and send
// MicrophoneViaNone when it closes.
func NewMicrophoneClaim(via string) (Event, error) {
	claim := MicrophoneClaim{Via: via}
	if err := claim.Validate(); err != nil {
		return Event{}, err
	}
	data, err := json.Marshal(claim)
	if err != nil {
		return Event{}, err
	}
	return Event{Capability: MicrophoneCapability.Name, Name: protocol.MicrophoneSetEvent, Data: data}, nil
}

// NewMicrophoneStatus asks which other plugins are using a microphone. The
// result value is a MicrophoneStatus. A host without microphone.v1, or without
// an approved grant for it, answers with an error instead.
func NewMicrophoneStatus(operationID string) Call {
	return Call{ID: 1, OperationID: operationID, Capability: MicrophoneCapability.Name, Version: MicrophoneCapability.Version,
		Method: protocol.MicrophoneStatusMethod, DeadlineUnixMS: time.Now().Add(microphoneStatusTimeout).UnixMilli(), Params: json.RawMessage(`{}`)}
}

// microphoneRequestVersion refuses a status call locally when the host did not
// negotiate the capability. Sending it would end the whole connection.
func microphoneRequestVersion(call Call, stream *Stream) (Call, bool) {
	n, ready := stream.Negotiation()
	if protocol.ValidateMicrophoneStatusCall(call) == nil && ready {
		for _, c := range n.Capabilities {
			if c.Name == MicrophoneCapability.Name && c.Version.Major == MicrophoneCapability.Version.Major {
				call.Version = c.Version
				return call, false
			}
		}
	}
	return call, true
}
