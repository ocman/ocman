package plugin_test

import (
	"encoding/json"
	"net"
	"strings"
	"testing"

	"github.com/ocman/ocman/sdk/plugin"
	"github.com/ocman/ocman/sdk/protocol"
)

func TestNewMicrophoneClaim(t *testing.T) {
	event, err := plugin.NewMicrophoneClaim(plugin.MicrophoneViaBrowser)
	if err != nil {
		t.Fatal(err)
	}
	if claim, err := protocol.DecodeMicrophoneClaim(event); err != nil || claim.Via != plugin.MicrophoneViaBrowser {
		t.Fatalf("claim: %+v %v", claim, err)
	}
	if _, err := plugin.NewMicrophoneClaim("phone"); err == nil {
		t.Fatal("unknown source accepted")
	}
}

// A plugin must keep working on a host that does not know microphone.v1.
func TestMicrophoneStatusFollowsNegotiation(t *testing.T) {
	for _, supported := range []bool{true, false} {
		host, child := net.Pipe()
		t.Cleanup(func() { _ = host.Close() })
		d := description()
		d.Capabilities = append(d.Capabilities, plugin.MicrophoneCapability)
		d.RequestedGrants = append(d.RequestedGrants, plugin.MicrophoneReadGrant)
		requests, done := make(chan plugin.Request), make(chan error, 1)
		go func() {
			done <- plugin.RunWithRequests(t.Context(), plugin.ModeServe, strings.Repeat("ab", 32), d, child, child, nil, nil, requests)
		}()
		enc, dec := plugin.NewEncoder(host), plugin.NewDecoder(host)
		if _, err := dec.Decode(); err != nil {
			t.Fatal(err)
		}
		capabilities := d.Capabilities
		if !supported {
			capabilities = capabilities[:1]
		}
		n, err := plugin.Negotiate(plugin.Version{Major: 1}, capabilities, d)
		if err != nil {
			t.Fatal(err)
		}
		if err := enc.Encode(plugin.Envelope{Type: plugin.TypeHello, Hello: &plugin.Hello{Mode: plugin.ModeServe, Accepted: &n}}); err != nil {
			t.Fatal(err)
		}
		// Two calls: a refusal must not end the connection.
		for range 2 {
			replies := make(chan plugin.Result, 1)
			requests <- plugin.Request{Call: plugin.NewMicrophoneStatus("status"), Replies: replies}
			if supported {
				frame, err := dec.Decode()
				if err != nil || frame.Call == nil || protocol.ValidateMicrophoneStatusCall(*frame.Call) != nil {
					t.Fatalf("status call: %+v %v", frame, err)
				}
				if err := enc.Encode(plugin.Envelope{Type: plugin.TypeResult, Result: &plugin.Result{ID: frame.Call.ID, Value: json.RawMessage(`{"uses":[]}`)}}); err != nil {
					t.Fatal(err)
				}
			}
			if r := <-replies; (r.Error == nil) != supported {
				t.Fatalf("supported %v: %+v", supported, r)
			}
		}
		if err := enc.Encode(plugin.Envelope{Type: plugin.TypeShutdown, Shutdown: &plugin.Shutdown{}}); err != nil {
			t.Fatal(err)
		}
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
}
