package local

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/ocruntime"
)

// Every supervisor launch creates a directory holding its socket and spooled
// conversation content. Only a tracked supervisor may keep one.
func TestStoppedSupervisorsLeaveNoRuntimeDirectory(t *testing.T) {
	m, root, dir := providerManager(t)
	config := "a"
	m.Runtime.Identity = func() string { return config }
	directories := func() string {
		paths, err := filepath.Glob(filepath.Join(dir, "fake-*", "spool"))
		if err != nil {
			t.Fatal(err)
		}
		return strings.Join(paths, "\n")
	}
	ensure := func(step string) string {
		t.Helper()
		result, err := m.ensureRoot(t.Context(), root)
		if err != nil {
			t.Fatalf("%s: %v", step, err)
		}
		want := filepath.Join(filepath.Dir(strings.TrimPrefix(result.Endpoint, "unix://")), "spool")
		if got := directories(); got != want {
			t.Fatalf("%s left runtime directories:\n%s\nwant only\n%s", step, got, want)
		}
		return result.Runtime.ID
	}
	first := ensure("launch")
	config = "b"
	second := ensure("replacement")
	if first == second {
		t.Fatal("identity change did not replace the supervisor")
	}
	inst := &ocruntime.Instance{ID: second, Kind: ocruntime.KindProviderTmux}
	if err := m.Runtime.Stop(t.Context(), inst); err != nil { // crashed: the row still names it
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		if alive, err := m.Runtime.Alive(t.Context(), inst); err == nil && !alive {
			break
		} else if time.Now().After(deadline) {
			t.Fatalf("supervisor still alive: %v", err)
		}
		time.Sleep(20 * time.Millisecond)
	}
	ensure("relaunch after a crash")
	culled, err := m.CullIdle(t.Context(), root, func(context.Context) (bool, error) { return true, nil }, func() {})
	if err != nil || !culled {
		t.Fatalf("cull: %v %v", culled, err)
	}
	if got := directories(); got != "" {
		t.Fatalf("idle cull left runtime directories:\n%s", got)
	}
}
