package procgroup

import (
	"os/exec"
	"syscall"
	"testing"
	"time"
)

func TestRunningIgnoresZombies(t *testing.T) {
	cmd := exec.Command("sleep", "60")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	group := cmd.Process.Pid
	if running, err := Running(group); err != nil || !running {
		t.Fatalf("started: %v, %v", running, err)
	}
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	// Not reaped yet, so the group still exists.
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		running, err := Running(group)
		if err != nil {
			t.Fatal(err)
		}
		if !running {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("a zombie counts as running")
		}
	}
}

func TestRunningReportsAFailedProbe(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	if _, err := Running(1); err == nil {
		t.Fatal("no error without ps")
	}
}
