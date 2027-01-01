package local

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/ocman/ocman/internal/ocruntime"
	"github.com/ocman/ocman/internal/providerprotocol"
	"github.com/ocman/ocman/internal/providersupervisor/providertest"
	"github.com/ocman/ocman/internal/state"
)

// A supervisor from an earlier ocman build is replaced once idle, and keeps
// taking work until then.
func TestProviderReplacesEarlierBuildOnlyWhenIdle(t *testing.T) {
	for _, recover := range []bool{false, true} {
		m, root, dir := providerManager(t)
		old := providertest.Start(t, m.Runtime.Binary, providerprotocol.CurrentVersion)
		event := func(status string) {
			props := json.RawMessage(`{"sessionID":"s","status":{"type":"` + status + `"}}`)
			if code := providertest.Call(t, old.Client, "POST", "/test/event", providerprotocol.Event{Type: "session.status", Properties: props}, nil); code != 204 {
				t.Fatal(code)
			}
		}
		event("busy")
		if err := os.WriteFile(filepath.Join(dir, "fake-root-0-000000000000.pid"), []byte(strconv.Itoa(old.Cmd.Process.Pid)), 0600); err != nil {
			t.Fatal(err)
		}
		// Named like a launch, by a build other than this one.
		row := state.ManagedInstance{Endpoint: "unix://" + old.Socket, Kind: ocruntime.KindProviderTmux, RuntimeID: "fake-root-0-000000000000"}
		if err := m.State.UpsertManagedProvider(t.Context(), "fake", root, row); err != nil {
			t.Fatal(err)
		}
		ensure := func() string {
			if recover {
				result, ok, err := m.Recover(t.Context(), root)
				if err != nil || !ok {
					t.Fatal(ok, err)
				}
				return result.Endpoint
			}
			result, err := m.ensureRoot(t.Context(), root)
			if err != nil {
				t.Fatal(err)
			}
			return result.Endpoint
		}
		if got := ensure(); got != row.Endpoint {
			t.Fatal("replaced a busy supervisor", got)
		}
		event("busy") // still served, so not draining
		event("idle")
		// The finished turn has not been recorded yet.
		if got := ensure(); got != row.Endpoint {
			t.Fatal("dropped an unrecorded turn", got)
		}
		idle := providertest.Start(t, m.Runtime.Binary, providerprotocol.CurrentVersion)
		if err := os.WriteFile(filepath.Join(dir, "fake-root-0-000000000000.pid"), []byte(strconv.Itoa(idle.Cmd.Process.Pid)), 0600); err != nil {
			t.Fatal(err)
		}
		row.Endpoint = "unix://" + idle.Socket
		if err := m.State.UpsertManagedProvider(t.Context(), "fake", root, row); err != nil {
			t.Fatal(err)
		}
		got := ensure()
		if got == row.Endpoint {
			t.Fatal("kept an idle supervisor from an earlier build")
		}
		if again := ensure(); again != got {
			t.Fatal("replaced a supervisor of this build", got, again)
		}
	}
}
