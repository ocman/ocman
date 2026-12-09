package local

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

func TestDoctorReportsMixedResults(t *testing.T) {
	origLook := lookPath
	t.Cleanup(func() { lookPath = origLook })
	lookPath = func(bin string) (string, error) {
		if bin == "tmux" {
			return "", errors.New("not found")
		}
		return "/bin/" + bin, nil
	}

	dir := t.TempDir()
	checks := (&Host{deps: Deps{StateDir: dir}}).Doctor(context.Background())
	byID := map[string]bool{}
	for _, c := range checks {
		byID[c.ID] = c.OK
		if !c.OK && c.Hint == "" {
			t.Errorf("%s failed without hint", c.ID)
		}
	}
	for id, ok := range map[string]bool{"opencode": true, "tmux": false, "git": true, "state-dir": true} {
		if got, seen := byID[id]; !seen || got != ok {
			t.Errorf("%s ok=%v seen=%v, want %v", id, got, seen, ok)
		}
	}

	if c := stateDirCheck(filepath.Join(dir, "missing")); c.OK {
		t.Errorf("missing state dir reported ok: %+v", c)
	}
}

func TestDoctorChecksCodexAdapterOnlyWhenEnabled(t *testing.T) {
	original := lookPath
	t.Cleanup(func() { lookPath = original })
	lookPath = func(bin string) (string, error) {
		if bin == "codex-acp" {
			return "", errors.New("missing")
		}
		return "/bin/" + bin, nil
	}
	for _, enabled := range []bool{false, true} {
		checks := New(Deps{PlatformEnabled: func(id string) bool { return enabled && id == "codex" }}).Doctor(t.Context())
		found := false
		for _, check := range checks {
			if check.ID == "codex-acp" {
				found = true
				if check.OK || !check.Required || !strings.Contains(check.Hint, "pnpm add -g @agentclientprotocol/codex-acp@2.5.0") {
					t.Fatalf("adapter check = %+v", check)
				}
			}
		}
		if found != enabled {
			t.Fatalf("adapter check present = %v, enabled = %v", found, enabled)
		}
	}
}

func TestDoctorChecksAntigravityOnlyWhenEnabled(t *testing.T) {
	original := lookPath
	t.Cleanup(func() { lookPath = original })
	lookPath = func(bin string) (string, error) {
		if bin == "agy" {
			return "", errors.New("missing")
		}
		return "/bin/" + bin, nil
	}
	for _, enabled := range []bool{false, true} {
		checks := New(Deps{PlatformEnabled: func(id string) bool { return enabled && id == "antigravity" }}).Doctor(t.Context())
		found := false
		for _, check := range checks {
			switch check.ID {
			case "agy":
				found = true
				if check.OK || check.Required || !strings.Contains(check.Hint, "https://antigravity.google/cli") {
					t.Fatalf("CLI check = %+v", check)
				}
			case "tmux":
				if check.Required {
					t.Fatalf("tmux required with Antigravity enabled = %v", enabled)
				}
			}
		}
		if found != enabled {
			t.Fatalf("Antigravity check present = %v, enabled = %v", found, enabled)
		}
	}
}

func TestDoctorKeepsAntigravityExecutionDependenciesOptional(t *testing.T) {
	original := lookPath
	t.Cleanup(func() { lookPath = original })
	lookPath = func(bin string) (string, error) {
		if bin == "agy" || bin == "tmux" {
			return "", errors.New("missing")
		}
		return "/bin/" + bin, nil
	}
	// Antigravity history and other platforms stay usable without agy or
	// tmux; the connection check reports execution readiness instead.
	checks := New(Deps{PlatformEnabled: func(id string) bool { return id == "antigravity" }}).Doctor(t.Context())
	seen := map[string]bool{}
	for _, check := range checks {
		if !check.OK && check.Required {
			t.Fatalf("missing Antigravity execution dependency blocks the dashboard: %+v", check)
		}
		seen[check.ID] = true
	}
	if !seen["agy"] || !seen["tmux"] {
		t.Fatalf("Antigravity checks missing: %+v", checks)
	}
}
