package claudeprovider

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Earlier versions kept every session's config beside the token file. One may
// still be read by a child of a supervisor that outlived the upgrade.
func TestSweepMCPConfigsKeepsThoseOfRunningSupervisors(t *testing.T) {
	data := t.TempDir()
	runtimes := filepath.Join(data, "p")
	write := func(path string, hours int) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		at := time.Now().Add(-time.Duration(hours) * time.Hour)
		if err := os.Chtimes(path, at, at); err != nil {
			t.Fatal(err)
		}
	}
	const ancient, old, recent = "claude-mcp-00000000000a.json", "claude-mcp-00000000000b.json", "claude-mcp-00000000000c.json"
	others := []string{"mcp-token", "claude-mcp-notes.json", "claude-mcp-00000000000d.json.bak"}
	reset := func() {
		write(filepath.Join(data, ancient), 48)
		write(filepath.Join(data, old), 5)
		write(filepath.Join(data, recent), 0)
	}
	for _, name := range others {
		write(filepath.Join(data, name), 48)
	}
	reset()
	sweep := func(step string, want ...string) {
		t.Helper()
		err := sweepMCPConfigs(t.Context(), data, runtimes, func(_ context.Context, _, name string) (bool, error) {
			switch name {
			case "claudecode-stopped":
				return true, nil
			case "claudecode-unsure":
				return false, errors.New("tmux unavailable")
			}
			return false, nil
		})
		if err != nil {
			t.Fatalf("%s: %v", step, err)
		}
		left := map[string]bool{}
		for _, name := range append(want, others...) {
			left[name] = true
		}
		for _, name := range append([]string{ancient, old, recent}, others...) {
			if _, err := os.Stat(filepath.Join(data, name)); (err == nil) != left[name] {
				t.Errorf("%s: %s kept=%v", step, name, err == nil)
			}
		}
	}
	sweep("no supervisors", recent)

	reset()
	write(filepath.Join(runtimes, "claudecode-stopped", "s"), 72)
	write(filepath.Join(runtimes, "codex-running", "s"), 72)
	write(filepath.Join(runtimes, "claudecode-running", "s"), 6)
	sweep("running supervisor", old, recent)

	reset()
	write(filepath.Join(runtimes, "claudecode-unsure", "s"), 72)
	sweep("uncertain supervisor", ancient, old, recent)

	if err := os.Remove(filepath.Join(runtimes, "claudecode-unsure", "s")); err != nil {
		t.Fatal(err)
	}
	sweep("starting supervisor", ancient, old, recent)

	if err := SweepMCPConfigs(t.Context(), filepath.Join(data, "missing"), runtimes); err == nil {
		t.Error("unreadable data directory ignored")
	}
	if err := SweepMCPConfigs(t.Context(), data, filepath.Join(data, "mcp-token")); err == nil {
		t.Error("unreadable runtime directory ignored")
	}
}
