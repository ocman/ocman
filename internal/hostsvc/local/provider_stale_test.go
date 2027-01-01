package local

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/hostsvc"
	"github.com/ocman/ocman/internal/ocruntime"
	"github.com/ocman/ocman/internal/providerprotocol"
	"github.com/ocman/ocman/internal/providersupervisor"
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
		resp, err := old.Client.Get("http://provider/test/idle")
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		// The finished turn has not been recorded yet.
		if got := ensure(); got != row.Endpoint {
			t.Fatal("dropped an unrecorded turn", got)
		}
		// The third event was the idle edge.
		if code := providertest.Call(t, old.Client, "POST", "/sessions/s/ack", providerprotocol.TurnAck{Sequence: 3}, nil); code != 204 {
			t.Fatal(code)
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

// Nothing else may ensure a root after startup, so a kept supervisor is retried.
func TestProviderUntilCurrentRetriesAKeptSupervisor(t *testing.T) {
	m := &ProviderManager{Runtime: ocruntime.NewBackendRuntime("fake", os.Args[0], t.TempDir()), StaleRetry: time.Millisecond}
	stale := &hostsvc.EnsureRuntimeResult{Runtime: ocruntime.Instance{ID: "fake-root-0-000000000000"}}
	calls := 0
	err := m.UntilCurrent(t.Context(), "/root", func() (*hostsvc.EnsureRuntimeResult, bool, error) {
		if calls++; calls < 3 {
			return stale, true, nil
		}
		return &hostsvc.EnsureRuntimeResult{Runtime: ocruntime.Instance{ID: "replaced"}}, true, nil
	})
	if err != nil || calls != 3 {
		t.Fatal(calls, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := m.UntilCurrent(ctx, "/root", func() (*hostsvc.EnsureRuntimeResult, bool, error) { return stale, true, nil }); err != nil {
		t.Fatal(err)
	}
}

// A supervisor from before preserve=1 would stop despite schedules or
// unrecorded turns, and one that only advertises preserveDrain refuses turns
// without marking them, so neither is stopped for being old.
func TestProviderKeepsASupervisorWithoutAReplacementDrain(t *testing.T) {
	dir := providertest.Directory(t)
	sup := providersupervisor.New(providersupervisor.Backend{})
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/hello" {
			_ = json.NewEncoder(w).Encode(map[string]any{"providerId": "fake", "protocolVersion": providerprotocol.CurrentVersion, "cliVersion": "test", "preserveDrain": true})
			return
		}
		sup.ServeHTTP(w, r)
	})}
	socket := filepath.Join(dir, "s")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() { _ = server.Close() })
	runtime := ocruntime.NewBackendRuntime("fake", os.Args[0], dir)
	idle, err := runtime.DrainStale(t.Context(), &ocruntime.Instance{Endpoint: "unix://" + socket}, "build")
	if err != nil || idle {
		t.Fatal(idle, err)
	}
	if err := sup.BeginTurn("next", nil); err != nil {
		t.Fatal("legacy supervisor was paused:", err)
	}
}

// A supervisor is registered before it listens, so a recovery that cannot
// reach a running one tries again.
func TestProviderUntilCurrentRetriesASupervisorThatIsStarting(t *testing.T) {
	m, root, dir := providerManager(t)
	m.StaleRetry = time.Millisecond
	const id = "fake-root-0-000000000000"
	pid := filepath.Join(dir, id+".pid")
	if err := os.WriteFile(pid, []byte(strconv.Itoa(os.Getpid())), 0600); err != nil {
		t.Fatal(err)
	}
	row := state.ManagedInstance{Endpoint: "unix://" + filepath.Join(dir, "absent"), Kind: ocruntime.KindProviderTmux, RuntimeID: id}
	if err := m.State.UpsertManagedProvider(t.Context(), "fake", root, row); err != nil {
		t.Fatal(err)
	}
	calls := 0
	if err := m.UntilCurrent(t.Context(), root, func() (*hostsvc.EnsureRuntimeResult, bool, error) {
		if calls++; calls == 3 {
			// It ended instead: nothing is left to wait for.
			if err := os.Remove(pid); err != nil {
				t.Fatal(err)
			}
		}
		return m.Recover(t.Context(), root)
	}); err != nil || calls != 3 {
		t.Fatal(calls, err)
	}
}
