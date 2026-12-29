package protocol

import (
	"encoding/json"
	"reflect"
	"slices"
	"time"
)

// MicrophoneCapability is microphone.v1. A plugin claims that it is using a
// microphone, and other plugins on the same owner can read those claims. The
// host only passes the fact on: it never grants or blocks access to a device.
var MicrophoneCapability = Capability{Name: "microphone", Version: Version{Major: 1}}

const (
	// MicrophoneClaimGrant allows publishing a claim.
	MicrophoneClaimGrant = "microphone.claim"
	// MicrophoneReadGrant allows reading the claims of other plugins.
	MicrophoneReadGrant = "microphone.read"

	MicrophoneSetEvent     = "set"
	MicrophoneStatusMethod = "status"

	// MicrophoneViaBrowser is capture in an ocman browser tab. The operating
	// system attributes it to the browser, not to the plugin.
	MicrophoneViaBrowser = "browser"
	// MicrophoneViaNative is capture by the plugin's own process or a helper.
	MicrophoneViaNative = "native"
	// MicrophoneViaNone releases the claim.
	MicrophoneViaNone = "none"

	// MicrophoneClaimTTL is how long a claim lasts unless it is sent again.
	MicrophoneClaimTTL = 30 * time.Second
)

// MicrophoneClaim replaces the plugin's previous claim.
type MicrophoneClaim struct {
	Via string `json:"via"`
}

func (c MicrophoneClaim) Validate() error {
	if !slices.Contains([]string{MicrophoneViaBrowser, MicrophoneViaNative, MicrophoneViaNone}, c.Via) {
		return ErrInvalidMessage
	}
	return nil
}

// MicrophoneUse is one plugin's current claim.
type MicrophoneUse struct {
	PluginID string `json:"pluginId"`
	Via      string `json:"via"`
}

// MicrophoneStatus lists the current claims of other plugins, by plugin ID.
type MicrophoneStatus struct {
	Uses []MicrophoneUse `json:"uses"`
}

// DecodeMicrophoneClaim accepts only the closed claim schema.
func DecodeMicrophoneClaim(event Event) (MicrophoneClaim, error) {
	var claim MicrophoneClaim
	var raw any
	if event.Capability != MicrophoneCapability.Name || event.Name != MicrophoneSetEvent || len(event.Data) > 128 ||
		checkJSON(event.Data) != nil || json.Unmarshal(event.Data, &claim) != nil || json.Unmarshal(event.Data, &raw) != nil ||
		!reflect.DeepEqual(raw, map[string]any{"via": claim.Via}) {
		return MicrophoneClaim{}, ErrInvalidMessage
	}
	return claim, claim.Validate()
}

// ValidateMicrophoneStatusCall accepts a status call without parameters.
func ValidateMicrophoneStatusCall(c Call) error {
	var params map[string]json.RawMessage
	if !microphoneRequestMethod(c) || json.Unmarshal(c.Params, &params) != nil || params == nil || len(params) != 0 {
		return ErrInvalidMessage
	}
	return nil
}

func microphoneRequestMethod(c Call) bool {
	return c.Capability == MicrophoneCapability.Name && c.Version.Major == MicrophoneCapability.Version.Major && c.Method == MicrophoneStatusMethod
}

func (d Description) offersMicrophone() bool {
	return slices.ContainsFunc(d.Capabilities, func(c Capability) bool {
		return c.Name == MicrophoneCapability.Name && c.Version.Major == MicrophoneCapability.Version.Major
	})
}

func (d Description) microphoneGranted(grants []string, grant string) bool {
	return d.offersMicrophone() && slices.Contains(d.RequestedGrants, grant) && slices.Contains(grants, grant)
}

// MicrophoneClaimAllowed checks both the opt-in and the owner's approved grant.
func (d Description) MicrophoneClaimAllowed(grants []string) bool {
	return d.microphoneGranted(grants, MicrophoneClaimGrant)
}

// MicrophoneReadAllowed checks both the opt-in and the owner's approved grant.
func (d Description) MicrophoneReadAllowed(grants []string) bool {
	return d.microphoneGranted(grants, MicrophoneReadGrant)
}

// MicrophoneUse reads the current child connection's unexpired claim, if any.
func (p *Process) MicrophoneUse(at time.Time) (via string, ok bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.ctx.Err() != nil || p.health.Status != "ready" || p.microphone.Via == "" || !at.Before(p.microphoneUntil) {
		return "", false
	}
	return p.microphone.Via, true
}

func (p *Process) setMicrophone(claim MicrophoneClaim, at time.Time) {
	if claim.Via == MicrophoneViaNone {
		claim = MicrophoneClaim{}
	}
	p.mu.Lock()
	p.microphone, p.microphoneUntil = claim, at.Add(MicrophoneClaimTTL)
	p.mu.Unlock()
}
