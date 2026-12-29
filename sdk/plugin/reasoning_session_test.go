package plugin_test

import (
	"encoding/json"
	"testing"

	"github.com/ocman/ocman/sdk/plugin"
)

func TestReasoningRunFollowsNegotiation(t *testing.T) {
	for _, tc := range []struct {
		name string
		host plugin.Version
		sent bool
	}{
		{"older host", plugin.ErrorSessionCapability.Version, false},
		{"current host", plugin.ReasoningSessionCapability.Version, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			enc, dec, requests, done := requestConnection(t, 1, true, plugin.ReasoningSessionCapability.Version, tc.host)
			// Permission rules need an older minor than reasoning does.
			call, err := plugin.NewSessionRun("run", plugin.SessionRunParams{Prompt: "go", Model: "p/m", Reasoning: "low",
				PermissionRules: []plugin.SessionPermissionRule{{Permission: "bash", Pattern: "*", Action: "deny"}}})
			if err != nil {
				t.Fatal(err)
			}
			if call.Version != plugin.ReasoningSessionCapability.Version {
				t.Fatalf("constructor version %+v", call.Version)
			}
			replies := make(chan plugin.Result, 1)
			requests <- plugin.Request{Call: call, Replies: replies}
			if tc.sent {
				frame, err := dec.Decode()
				if err != nil || frame.Call == nil || frame.Call.Version != tc.host {
					t.Fatalf("unexpected request: %+v %v", frame, err)
				}
				var params plugin.SessionRunParams
				if err := json.Unmarshal(frame.Call.Params, &params); err != nil || params.Reasoning != "low" {
					t.Fatalf("effort lost: %s (%v)", frame.Call.Params, err)
				}
				if err := enc.Encode(plugin.Envelope{Type: plugin.TypeResult, Result: &plugin.Result{ID: frame.Call.ID, Value: json.RawMessage(`{"sessionId":"s"}`)}}); err != nil {
					t.Fatal(err)
				}
			}
			result := <-replies
			if refused := result.Error != nil && result.Error.Category == plugin.ErrorInvalidArgument; refused == tc.sent {
				t.Fatalf("result: %+v", result)
			}
			if err := enc.Encode(plugin.Envelope{Type: plugin.TypeShutdown, Shutdown: &plugin.Shutdown{}}); err != nil {
				t.Fatal(err)
			}
			if err := <-done; err != nil {
				t.Fatal(err)
			}
		})
	}
}
