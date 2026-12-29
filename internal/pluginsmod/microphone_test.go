package pluginsmod

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/state/statetest"
	"github.com/ocman/ocman/internal/testutil"
	"github.com/ocman/ocman/sdk/plugin"
	plugins "github.com/ocman/ocman/sdk/protocol"
)

func microphoneTestDescription(role string) plugins.Description {
	return plugins.Description{ID: "org.example." + role, Name: role, Version: "1", Protocol: plugins.Version{Major: 1}, Scope: plugins.ScopeOwner, MaxConcurrency: 1,
		Capabilities:    []plugins.Capability{plugins.MicrophoneCapability},
		RequestedGrants: []string{plugins.MicrophoneClaimGrant, plugins.MicrophoneReadGrant}}
}

// The talker claims a microphone until it finds a file named "release". The
// listener keeps writing the latest status it receives to "status".
func TestMicrophoneProcessHelper(t *testing.T) {
	role := os.Getenv("MICROPHONE_PROCESS_HELPER")
	if role == "" {
		return
	}
	mode := plugin.Mode(os.Args[len(os.Args)-1])
	events, requests := make(chan plugin.Event), make(chan plugin.Request)
	if mode == plugin.ModeServe {
		go func() {
			for ; ; time.Sleep(5 * time.Millisecond) {
				if role == "listener" {
					replies := make(chan plugin.Result, 1)
					requests <- plugin.Request{Call: plugin.NewMicrophoneStatus("status"), Replies: replies}
					data, _ := json.Marshal(<-replies)
					_ = os.WriteFile("status.tmp", data, 0600)
					_ = os.Rename("status.tmp", "status")
					continue
				}
				via := plugin.MicrophoneViaBrowser
				if _, err := os.Stat("release"); err == nil {
					via = plugin.MicrophoneViaNone
				}
				event, _ := plugin.NewMicrophoneClaim(via)
				events <- event
			}
		}()
	}
	if plugin.RunWithRequests(context.Background(), mode, os.Getenv("OCMAN_PLUGIN_TOKEN"), microphoneTestDescription(role), os.Stdin, os.Stdout, nil, events, requests) != nil {
		os.Exit(2)
	}
	os.Exit(0)
}

func TestPluginReadsMicrophoneClaimOfAnotherPlugin(t *testing.T) {
	ctx, root := t.Context(), t.TempDir()
	t.Setenv("OCMAN_PLUGIN_DIR", root)
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, role := range []string{"talker", "listener"} {
		testutil.WriteScript(t, filepath.Join(root, "ocman-plugin-"+role), "#!/bin/sh\nexport MICROPHONE_PROCESS_HELPER="+role+"\nexec '"+strings.ReplaceAll(executable, "'", "'\\''")+"' -test.run='^TestMicrophoneProcessHelper$' -- \"$@\"\n")
	}
	db := statetest.Open(t, Schema)
	m := bound(NewModule(Deps{Store: db}), ctx)
	t.Cleanup(m.Stop)
	if _, err := m.RescanPlugins(ctx); err != nil {
		t.Fatal(err)
	}
	const talker, listener = "org.example.talker", "org.example.listener"
	both := []string{plugins.MicrophoneClaimGrant, plugins.MicrophoneReadGrant}
	for _, id := range []string{talker, listener} {
		if err := db.SetPluginEnabled(ctx, id, true, both); err != nil {
			t.Fatal(err)
		}
	}
	if err := m.SyncPluginProcesses(ctx); err != nil {
		t.Fatal(err)
	}
	dir := func(id string) string {
		path, err := db.PluginDataDir(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return path
	}
	grant := func(id string, grants ...string) {
		if err := db.SetPluginGrants(ctx, id, grants); err != nil {
			t.Fatal(err)
		}
	}
	statusFile := filepath.Join(dir(listener), "status")
	want := func(what, value string, category plugins.ErrorCategory) {
		t.Helper()
		testutil.WaitFor(t, 10*time.Second, what, func() bool {
			data, err := os.ReadFile(statusFile)
			if err != nil && !errors.Is(err, os.ErrNotExist) {
				t.Fatal(err)
			}
			var r plugins.Result
			if json.Unmarshal(data, &r) != nil {
				return false
			}
			if category != "" {
				return r.Error != nil && r.Error.Category == category
			}
			return string(r.Value) == value
		})
	}
	const none, inUse = `{"uses":[]}`, `{"uses":[{"pluginId":"org.example.talker","via":"browser"}]}`

	want("the talker's claim", inUse, "")
	// The claimant itself does not see its own claim.
	if own, err := m.microphoneStatus(ctx, talker, plugin.NewMicrophoneStatus("status")); err != nil || len(own.Uses) != 0 {
		t.Fatalf("own claim: %+v %v", own, err)
	}
	// Current grants apply on every read, without restarting either process.
	grant(talker, plugins.MicrophoneReadGrant)
	want("no claim after revoking the claim grant", none, "")
	grant(talker, both...)
	want("the claim again", inUse, "")
	grant(listener, plugins.MicrophoneClaimGrant)
	want("a refusal after revoking the read grant", "", plugins.ErrorPermissionDenied)
	grant(listener, both...)
	want("the claim after approval", inUse, "")
	if err := os.WriteFile(filepath.Join(dir(talker), "release"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	want("no claim after release", none, "")
	if err := os.Remove(filepath.Join(dir(talker), "release")); err != nil {
		t.Fatal(err)
	}
	want("a new claim", inUse, "")
	if err := db.SetPluginEnabled(ctx, talker, false, nil); err != nil {
		t.Fatal(err)
	}
	if err := m.SyncPluginProcesses(ctx); err != nil {
		t.Fatal(err)
	}
	want("no claim after disabling the plugin", none, "")

	// Status takes no parameters.
	call := plugin.NewMicrophoneStatus("status")
	call.Params = json.RawMessage(`{"pluginId":"org.example.talker"}`)
	var wire *plugins.WireError
	if _, err := m.microphoneStatus(ctx, listener, call); !errors.As(err, &wire) || wire.Category != plugins.ErrorInvalidArgument {
		t.Fatalf("status with parameters: %v", err)
	}
	if _, err := NewModule(Deps{}).microphoneStatus(ctx, listener, plugin.NewMicrophoneStatus("status")); !errors.Is(err, plugins.ErrUnavailable) {
		t.Fatalf("status without a store: %v", err)
	}
}
