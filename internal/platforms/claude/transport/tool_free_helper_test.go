package claudecode

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/platforms/claude/provider/claudetest"
	"github.com/ocman/ocman/internal/platforms/platformtest"
)

type helperCall struct {
	Args   []string `json:"args"`
	Prompt string   `json:"prompt"`
	Cwd    string   `json:"cwd"`
}

func helperCalls(t *testing.T, dir string) map[int]helperCall {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	calls := map[int]helperCall{}
	for _, entry := range entries {
		var call helperCall
		data, _ := os.ReadFile(filepath.Join(dir, entry.Name()))
		if json.Unmarshal(data, &call) != nil {
			continue // still being written
		}
		pid, _ := strconv.Atoi(entry.Name())
		calls[pid] = call
	}
	return calls
}

func helperPlatform(t *testing.T, scenario string) (*claudePlatform, string) {
	t.Helper()
	dir, config := t.TempDir(), t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", config)
	t.Setenv("FAKE_CLAUDE_HELPER", scenario)
	t.Setenv("FAKE_CLAUDE_HELPER_DIR", dir)
	return &claudePlatform{cli: claudetest.Binary(t), configDir: config, slots: filepath.Join(t.TempDir(), "slots")}, dir
}

func TestToolFreeHelperConformance(t *testing.T) {
	platformtest.ToolFreeHelperConformance(t, func(t *testing.T, scenario platformtest.HelperScenario) platformtest.HelperHarness {
		p, dir := helperPlatform(t, string(scenario))
		return platformtest.HelperHarness{Helper: p, Directory: t.TempDir(), Model: "anthropic/claude-test",
			Prompts: func() (out []string) {
				for _, call := range helperCalls(t, dir) {
					out = append(out, call.Prompt)
				}
				return out
			},
			Alive: func() (out []string) {
				for pid, call := range helperCalls(t, dir) {
					if syscall.Kill(pid, 0) == nil {
						out = append(out, strconv.Itoa(pid))
					}
					if _, err := os.Stat(call.Cwd); err == nil {
						out = append(out, call.Cwd)
					}
				}
				return out
			},
			Running: func() (out []string) {
				for pid := range helperCalls(t, dir) {
					if syscall.Kill(pid, 0) == nil {
						out = append(out, strconv.Itoa(pid))
					}
				}
				return out
			},
			// Claude's only native record is the transcript store.
			Observed: func() string {
				var out strings.Builder
				_ = filepath.WalkDir(p.configDir, func(path string, _ os.DirEntry, _ error) error {
					data, _ := os.ReadFile(path)
					out.WriteString(path + string(data))
					return nil
				})
				return strings.TrimPrefix(out.String(), p.configDir)
			},
		}
	})
}

func TestToolFreeHelperCommand(t *testing.T) {
	p, dir := helperPlatform(t, "answers")
	project := t.TempDir()
	result, err := p.RunToolFreeHelper(t.Context(), platforms.ToolFreeHelperRequest{
		ID: platforms.NewHelperID(), Directory: project, Model: "anthropic/claude-opus", System: "system", Prompt: "see @/etc/passwd"})
	if err != nil {
		t.Fatal(err)
	}
	if u := result.Usage[0]; u.Provider != "anthropic" || u.Model != "claude-test" || u.Cost != 0.25 || u.TokensCacheRead != 5 {
		t.Fatalf("usage = %+v", u)
	}
	calls := helperCalls(t, dir)
	if len(calls) != 1 {
		t.Fatalf("launches = %+v", calls)
	}
	for _, call := range calls {
		var settings struct{ DisableAllHooks bool }
		if i := slices.Index(call.Args, "--settings"); i < 0 || json.Unmarshal([]byte(call.Args[i+1]), &settings) != nil || !settings.DisableAllHooks {
			t.Fatalf("hooks stay on: %q", call.Args)
		}
		if call.Cwd == project {
			t.Fatal("the helper loaded the project's settings")
		}
		if strings.Contains(call.Prompt, "@/etc") {
			t.Fatalf("a file mention in quoted data stayed live: %q", call.Prompt)
		}
		for flag, value := range map[string]string{"--tools": "", "--disallowedTools": "*", "--model": "claude-opus", "--system-prompt": "system"} {
			if i := slices.Index(call.Args, flag); i < 0 || call.Args[i+1] != value {
				t.Fatalf("%s is not %q in %q", flag, value, call.Args)
			}
		}
		if !slices.Contains(call.Args, "--no-session-persistence") || !slices.Contains(call.Args, "--strict-mcp-config") {
			t.Fatal(call.Args)
		}
	}
}

func TestToolFreeHelperFreesItsSlotWhenAChildKeepsStdoutOpen(t *testing.T) {
	p, dir := helperPlatform(t, "leaves-child")
	t.Cleanup(func() {
		data, _ := os.ReadFile(filepath.Join(dir, "child"))
		if pid, _ := strconv.Atoi(string(data)); pid > 0 {
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
	})
	started := time.Now()
	result, err := p.RunToolFreeHelper(t.Context(), platforms.ToolFreeHelperRequest{ID: platforms.NewHelperID(), Prompt: "q"})
	if err != nil || result.Text != platformtest.HelperAnswer || time.Since(started) > 20*time.Second {
		t.Fatalf("after %s: %+v, %v", time.Since(started), result, err)
	}
	data, _ := os.ReadFile(filepath.Join(dir, "child"))
	pid, _ := strconv.Atoi(string(data))
	if pid <= 0 {
		t.Fatalf("no child: %q", data)
	}
	// Stopped is enough: a container's PID 1 may reap it later, or never.
	stat, err := exec.Command("ps", "-o", "stat=", "-p", strconv.Itoa(pid)).Output()
	absent := errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) // ps fails for one, too
	if state := strings.TrimSpace(string(stat)); !absent && (err != nil || !strings.HasPrefix(state, "Z")) {
		t.Fatalf("child %d outlived its helper: %q, %v", pid, state, err)
	}
	slots, err := filepath.Glob(filepath.Join(p.slots, "aside-*"))
	if err != nil || len(slots) == 0 {
		t.Fatalf("slots = %v, %v", slots, err)
	}
	for _, slot := range slots {
		f, err := os.Open(slot)
		if err != nil {
			t.Fatal(err)
		}
		if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
			t.Fatalf("%s is still taken: %v", slot, err)
		}
		_ = f.Close()
	}
}

func TestToolFreeHelperFailureReasons(t *testing.T) {
	for _, scenario := range []string{"fails-as-success", "crashes"} {
		p, _ := helperPlatform(t, scenario)
		_, err := p.RunToolFreeHelper(t.Context(), platforms.ToolFreeHelperRequest{ID: platforms.NewHelperID(), Prompt: "q"})
		if err == nil || !strings.Contains(err.Error(), platformtest.HelperFailure) {
			t.Fatalf("%s: %v", scenario, err)
		}
	}
	p := &claudePlatform{cli: filepath.Join(t.TempDir(), "missing"), slots: filepath.Join(t.TempDir(), "slots"), connectionAccount: true}
	if _, err := p.RunToolFreeHelper(t.Context(), platforms.ToolFreeHelperRequest{ID: platforms.NewHelperID()}); err == nil {
		t.Fatal("missing CLI accepted")
	}
}

// No tool list and no init event both leave the restriction unproven.
func TestToolFreeHelperNeedsProofThatToolsAreOff(t *testing.T) {
	for _, scenario := range []string{"no-tool-list", "no-init"} {
		p, _ := helperPlatform(t, scenario)
		result, err := p.RunToolFreeHelper(t.Context(), platforms.ToolFreeHelperRequest{ID: platforms.NewHelperID(), Prompt: "q"})
		if !errors.Is(err, platforms.ErrHelperToolAccess) || result != nil && result.Text != "" {
			t.Fatalf("%s: %+v, %v", scenario, result, err)
		}
	}
}
