package protocol

import (
	"encoding/json"
	"testing"
	"time"
)

func TestDecodeMicrophoneClaimClosedPayload(t *testing.T) {
	event := func(raw string) Event {
		return Event{Capability: MicrophoneCapability.Name, Name: MicrophoneSetEvent, Data: json.RawMessage(raw)}
	}
	for _, via := range []string{MicrophoneViaBrowser, MicrophoneViaNative, MicrophoneViaNone} {
		if claim, err := DecodeMicrophoneClaim(event(`{"via":"` + via + `"}`)); err != nil || claim.Via != via {
			t.Errorf("%s: %+v %v", via, claim, err)
		}
	}
	for _, raw := range []string{`null`, `[]`, `{}`, `{"via":""}`, `{"via":null}`, `{"Via":"browser"}`, `{"via":"phone"}`,
		`{"via":"browser","via":"none"}`, `{"via":"browser","pluginId":"org.example.other"}`} {
		if _, err := DecodeMicrophoneClaim(event(raw)); err == nil {
			t.Errorf("accepted %s", raw)
		}
	}
	wrong := event(`{"via":"browser"}`)
	wrong.Name = "add"
	if _, err := DecodeMicrophoneClaim(wrong); err == nil {
		t.Error("accepted the wrong event name")
	}
}

func TestMicrophoneGrantsAreIndependent(t *testing.T) {
	d := *hello(ModeServe).Hello.Description
	d.Capabilities = append(d.Capabilities, MicrophoneCapability)
	if d.Validate() == nil {
		t.Fatal("declaration without a requested grant accepted")
	}
	both := []string{MicrophoneClaimGrant, MicrophoneReadGrant}
	for _, grant := range both {
		d.RequestedGrants = []string{grant}
		if err := d.Validate(); err != nil {
			t.Fatal(err)
		}
		claims := grant == MicrophoneClaimGrant
		if d.MicrophoneClaimAllowed(both) != claims || d.MicrophoneReadAllowed(both) == claims {
			t.Fatalf("%s implied the other grant", grant)
		}
		if d.MicrophoneClaimAllowed(nil) || d.MicrophoneReadAllowed(nil) {
			t.Fatalf("%s did not require approval", grant)
		}
	}
	d.Capabilities = nil
	if d.MicrophoneReadAllowed(both) {
		t.Fatal("grant without the capability was accepted")
	}
}

func TestMicrophoneClaimExpiresUnlessRenewed(t *testing.T) {
	p, at := &Process{ctx: t.Context()}, time.Now()
	browser := MicrophoneClaim{Via: MicrophoneViaBrowser}
	p.setMicrophone(browser, at)
	if _, ok := p.MicrophoneUse(at); ok {
		t.Fatal("claim exposed before the child was ready")
	}
	p.health.Status = "ready"
	if via, ok := p.MicrophoneUse(at.Add(MicrophoneClaimTTL - time.Second)); !ok || via != MicrophoneViaBrowser {
		t.Fatalf("claim: %q %v", via, ok)
	}
	if _, ok := p.MicrophoneUse(at.Add(MicrophoneClaimTTL)); ok {
		t.Fatal("claim outlived its lease")
	}
	p.setMicrophone(browser, at.Add(MicrophoneClaimTTL))
	if _, ok := p.MicrophoneUse(at.Add(MicrophoneClaimTTL)); !ok {
		t.Fatal("renewed claim expired")
	}
	p.setMicrophone(MicrophoneClaim{Via: MicrophoneViaNone}, at.Add(MicrophoneClaimTTL))
	if _, ok := p.MicrophoneUse(at.Add(MicrophoneClaimTTL)); ok {
		t.Fatal("released claim remains")
	}
}

func TestMicrophoneStatusCallHasNoParameters(t *testing.T) {
	valid := Call{Capability: MicrophoneCapability.Name, Version: MicrophoneCapability.Version, Method: MicrophoneStatusMethod, Params: json.RawMessage(`{}`)}
	if err := ValidateMicrophoneStatusCall(valid); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*Call){
		"method":     func(c *Call) { c.Method = "open" },
		"capability": func(c *Call) { c.Capability = "session" },
		"major":      func(c *Call) { c.Version.Major = 2 },
		"parameters": func(c *Call) { c.Params = json.RawMessage(`{"pluginId":"org.example.other"}`) },
		"null":       func(c *Call) { c.Params = json.RawMessage(`null`) },
	} {
		c := valid
		change(&c)
		if ValidateMicrophoneStatusCall(c) == nil {
			t.Errorf("accepted wrong %s", name)
		}
	}
}
