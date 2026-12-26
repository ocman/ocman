package plugin_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/ocman/ocman/sdk/plugin"
)

func TestManagedSessionCallsRefuseOlderHosts(t *testing.T) {
	managed, child := plugin.ManagedSessionCapability.Version, plugin.ChildSessionCapability.Version
	for name, build := range map[string]func() (plugin.Call, error){
		"status":  func() (plugin.Call, error) { return plugin.NewSessionStatus("op", "build-1") },
		"abort":   func() (plugin.Call, error) { return plugin.NewSessionAbort("op", "build-1") },
		"respond": func() (plugin.Call, error) { return plugin.NewSessionRespond("op", "build-1", "per", "reject") },
		"worktree": func() (plugin.Call, error) {
			return plugin.NewSessionRun("op", plugin.SessionRunParams{Prompt: "go", Worktree: &plugin.SessionWorktree{Branch: "feature"}})
		},
		"rules": func() (plugin.Call, error) {
			return plugin.NewSessionRun("op", plugin.SessionRunParams{Prompt: "go", PermissionRules: []plugin.SessionPermissionRule{{Permission: "bash", Pattern: "*", Action: "deny"}}})
		},
	} {
		for _, host := range []plugin.Version{child, managed} {
			t.Run(name, func(t *testing.T) {
				enc, dec, requests, done := requestConnection(t, 2, true, managed, host)
				call, err := build()
				if err != nil || call.Version != managed {
					t.Fatalf("built %+v: %v", call, err)
				}
				replies := make(chan plugin.Result, 1)
				requests <- plugin.Request{Call: call, Replies: replies}
				if host == child {
					if result := <-replies; result.Error == nil || result.Error.Category != plugin.ErrorInvalidArgument {
						t.Fatalf("downgraded on an older host: %+v", result)
					}
				} else {
					message, err := dec.Decode()
					if err != nil || message.Call == nil || message.Call.Method != call.Method || message.Call.Version != managed {
						t.Fatalf("sent %+v: %v", message, err)
					}
					if err := enc.Encode(plugin.Envelope{Type: plugin.TypeResult, Result: &plugin.Result{ID: message.Call.ID, Value: json.RawMessage(`{}`)}}); err != nil {
						t.Fatal(err)
					}
					<-replies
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
	if _, err := plugin.NewSessionRespond("op", "build-1", "per", "always"); err == nil {
		t.Fatal("standing approval accepted")
	}
}

// Rules within every per-rule limit can still exceed one frame once JSON
// escapes them. Only that request may fail: the connection carries other work.
func TestOversizedRunFailsWithoutClosingTheConnection(t *testing.T) {
	managed := plugin.ManagedSessionCapability.Version
	enc, dec, requests, done := requestConnection(t, 2, true, managed, managed)
	rules := make([]plugin.SessionPermissionRule, 200)
	for i := range rules {
		rules[i] = plugin.SessionPermissionRule{Permission: "bash", Pattern: strings.Repeat("<", 4096), Action: "deny"}
	}
	oversized, err := plugin.NewSessionRun("big", plugin.SessionRunParams{Prompt: "go", PermissionRules: rules})
	if err != nil {
		t.Fatal(err)
	}
	replies := make(chan plugin.Result, 1)
	requests <- plugin.Request{Call: oversized, Replies: replies}
	if result := <-replies; result.Error == nil || result.Error.Category != plugin.ErrorInvalidArgument {
		t.Fatalf("oversized run: %+v", result)
	}

	status, err := plugin.NewSessionStatus("op", "build-1")
	if err != nil {
		t.Fatal(err)
	}
	requests <- plugin.Request{Call: status, Replies: replies}
	message, err := dec.Decode()
	if err != nil || message.Call == nil || message.Call.Method != plugin.SessionStatusMethod {
		t.Fatalf("connection unusable after an oversized run: %+v, %v", message, err)
	}
	if err := enc.Encode(plugin.Envelope{Type: plugin.TypeResult, Result: &plugin.Result{ID: message.Call.ID, Value: json.RawMessage(`{}`)}}); err != nil {
		t.Fatal(err)
	}
	if result := <-replies; result.Error != nil {
		t.Fatalf("later call: %+v", result)
	}
	if err := enc.Encode(plugin.Envelope{Type: plugin.TypeShutdown, Shutdown: &plugin.Shutdown{}}); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
