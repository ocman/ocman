package claudecode

import (
	"net/http"
	"os"
	"path/filepath"
	"testing"

	hostlocal "github.com/ocman/ocman/internal/hostsvc/local"
	"github.com/ocman/ocman/internal/ocruntime"
	"github.com/ocman/ocman/internal/platforms/provider"
	"github.com/ocman/ocman/internal/state"
	"github.com/ocman/ocman/internal/state/statetest"
)

// A bound session skips Ensure while its supervisor answers, so a turn must
// still look for a replacement when that supervisor is from an earlier build.
func TestTurnOnAnEarlierBuildReensuresItsProject(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	idle := func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`[]`)) }
	old := nativeWorkAdapter(t, true, idle)
	replacement := nativeWorkSupervisor(t, true, idle)
	store := statetest.Open(t)
	// The row already names the supervisor that replaced the bound one.
	if err := store.UpsertManagedProvider(t.Context(), "claudecode", root, state.ManagedInstance{Endpoint: "unix://" + replacement, RuntimeID: "current"}); err != nil {
		t.Fatal(err)
	}
	c := &claudeProjects{ctx: t.Context(), statePath: filepath.Join(root, "sessions.json"), attached: make(chan struct{}),
		roots:    map[string]*claudeProject{root: {watched: watched{adapter: old}, endpoint: "unix:///p/claudecode-a-b-000000000000/s"}},
		sessions: map[string]*provider.Adapter{"s": old},
		mgr:      &hostlocal.ProviderManager{State: store, Runtime: ocruntime.NewBackendRuntime("claudecode", os.Args[0], root)}}
	if a, _, err := c.route(t.Context(), "s", false); err != nil || a != old {
		t.Fatal("a read replaced the adapter", err)
	}
	a, _, err := c.route(t.Context(), "s", true)
	if err != nil || a == old {
		t.Fatal("the turn stayed on the earlier build", err)
	}
	a.Close()
}
