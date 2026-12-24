package claudeprovider

import (
	"errors"
	"os/exec"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/platforms/claude/provider/claudetest"
)

// A helper whose processes can't be ended keeps its slot and stays on the
// cleanup list until they are gone.
func TestHelperKeepsItsSlotWhileAProcessLingers(t *testing.T) {
	config := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", config)
	t.Setenv("FAKE_CLAUDE_HELPER", "answers")
	t.Setenv("FAKE_CLAUDE_HELPER_DIR", t.TempDir())
	var gone atomic.Bool
	signal, running := signalGroup, groupRunning
	signalGroup = func(int, syscall.Signal) error { return nil }
	groupRunning = func(int) (bool, error) {
		if gone.Load() {
			return false, nil
		}
		return false, errors.New("cannot look") // not proof that it stopped
	}
	slots, id := t.TempDir(), platforms.NewHelperID()
	t.Cleanup(func() {
		gone.Store(true)
		waitGone(t, id)
		signalGroup, groupRunning = signal, running
	})
	result, err := ToolFreeHelper(t.Context(), slots, claudetest.Binary(t), platforms.ToolFreeHelperRequest{ID: id, Prompt: "q"})
	if !errors.Is(err, platforms.ErrHelperNotCleaned) || result == nil || result.Text == "" {
		t.Fatalf("result = %+v, %v", result, err)
	}
	if err := CleanToolFreeHelper(id); !errors.Is(err, platforms.ErrHelperNotCleaned) {
		t.Fatalf("cleanup = %v", err)
	}
	if _, ok, err := trySlot(slots, "aside", 1); ok || err != nil {
		t.Fatalf("the slot is free: %v", err)
	}
	gone.Store(true)
	waitGone(t, id)
	release, ok, err := trySlot(slots, "aside", 1)
	if !ok || err != nil {
		t.Fatalf("the slot is still taken: %v", err)
	}
	release()
}

// A container's PID 1 may never reap what a helper left behind.
func TestAnUnreapedProcessDoesNotHoldTheSlot(t *testing.T) {
	cmd := exec.Command("sleep", "60")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Wait() })
	if !endGroup(cmd.Process.Pid) {
		t.Fatal("a zombie counts as running")
	}
	if err := syscall.Kill(-cmd.Process.Pid, 0); errors.Is(err, syscall.ESRCH) {
		t.Fatal("the group was reaped, so this proves nothing")
	}
}

func waitGone(t *testing.T, id string) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); CleanToolFreeHelper(id) != nil; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("still lingering")
		}
	}
}
