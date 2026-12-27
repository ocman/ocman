package claudeprovider

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/ocruntime"
)

// Earlier versions kept every session's config beside the token file, and a
// supervisor that outlived the upgrade can still replace any of them.
func TestSweepMCPConfigsWaitsForEarlierSupervisors(t *testing.T) {
	leftovers := []string{"claude-mcp-00000000000a.json", "claude-mcp-00000000000b.json.tmp123"}
	others := []string{"claude-mcp-00000000000c.json", "mcp-token", "claude-mcp-notes.json", "claude-mcp-00000000000d.json.bak", "claude-mcp-00000000000d.json.tmp"}
	probe := func(_ context.Context, _, name string) (bool, error) {
		if name == "claudecode-unsure" {
			return false, errors.New("tmux unavailable")
		}
		return name == "claudecode-stopped", nil
	}
	for name, tc := range map[string]struct {
		instances []string
		kept      bool
	}{
		"no supervisors":      {nil, false},
		"stopped supervisor":  {[]string{"claudecode-stopped/spool"}, false},
		"other platform":      {[]string{"codex-running/spool"}, false},
		"current supervisor":  {[]string{"claudecode-running/mcp"}, false},
		"earlier supervisor":  {[]string{"claudecode-current/mcp", "claudecode-earlier/spool"}, true},
		"uncertain liveness":  {[]string{"claudecode-unsure/spool"}, true},
		"starting supervisor": {[]string{"claudecode-starting"}, true},
	} {
		t.Run(name, func(t *testing.T) {
			data := t.TempDir()
			runtimes := filepath.Join(data, "p")
			for _, dir := range tc.instances {
				if err := os.MkdirAll(filepath.Join(runtimes, dir), 0o700); err != nil {
					t.Fatal(err)
				}
			}
			for _, file := range append(leftovers, others...) {
				if err := os.WriteFile(filepath.Join(data, file), nil, 0o600); err != nil {
					t.Fatal(err)
				}
				if file == "claude-mcp-00000000000c.json" {
					continue // just written
				}
				old := time.Now().Add(-2 * ocruntime.InstanceGrace)
				if err := os.Chtimes(filepath.Join(data, file), old, old); err != nil {
					t.Fatal(err)
				}
			}
			if err := sweepMCPConfigs(t.Context(), data, runtimes, probe); (err != nil) != (name == "uncertain liveness") {
				t.Fatal(err)
			}
			for i, file := range append(leftovers, others...) {
				_, err := os.Stat(filepath.Join(data, file))
				if want := tc.kept || i >= len(leftovers); (err == nil) != want {
					t.Errorf("%s kept=%v, want %v", file, err == nil, want)
				}
			}
		})
	}
	data := t.TempDir()
	if err := SweepMCPConfigs(t.Context(), filepath.Join(data, "missing"), data); err == nil {
		t.Error("unreadable data directory ignored")
	}
	file := filepath.Join(data, "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := SweepMCPConfigs(t.Context(), data, file); err == nil {
		t.Error("unreadable runtime directory ignored")
	}
}
