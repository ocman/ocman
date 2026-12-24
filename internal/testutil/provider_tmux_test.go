package testutil

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/procgroup"
)

func TestStopProcessGroupRejectsUnsafeIDs(t *testing.T) {
	for _, pid := range []int{-1, 0, 1, syscall.Getpgrp()} {
		if err := StopProcessGroup(pid); err == nil {
			t.Errorf("accepted unsafe group %d", pid)
		}
	}
}

func TestStopProcessGroupAcceptsExitedUnreapedChild(t *testing.T) {
	cmd := exec.Command("/bin/sh", "-c", "exit 0")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Wait() })
	WaitFor(t, 5*time.Second, "unreaped child exited", func() bool {
		running, err := procgroup.Running(cmd.Process.Pid)
		return err == nil && !running
	})
	if err := StopProcessGroup(cmd.Process.Pid); err != nil {
		t.Fatalf("already-exited group: %v", err)
	}
}

func TestStopProcessGroupEscalates(t *testing.T) {
	ready := filepath.Join(t.TempDir(), "ready")
	cmd := exec.Command("/bin/sh", "-c", `trap '' TERM; printf ready > "$1"; while :; do sleep 1; done`, "sh", ready)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); _ = cmd.Wait() })
	WaitFor(t, 5*time.Second, "signal handler installed", func() bool {
		_, err := os.Stat(ready)
		return err == nil
	})
	if err := StopProcessGroup(cmd.Process.Pid); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err == nil {
		t.Fatal("signal-ignoring process exited successfully instead of being killed")
	}
	if running, err := procgroup.Running(cmd.Process.Pid); err != nil || running {
		t.Fatalf("group still executing: running=%v err=%v", running, err)
	}
	if err := StopProcessGroup(cmd.Process.Pid); err != nil {
		t.Fatalf("repeated stop: %v", err)
	}
}

func TestStopProcessGroupProbeFailureStillKills(t *testing.T) {
	ready := filepath.Join(t.TempDir(), "ready")
	cmd := exec.Command("/bin/sh", "-c", `trap '' TERM; printf ready > "$1"; exec sleep 30`, "sh", ready)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); _ = cmd.Wait() })
	WaitFor(t, 5*time.Second, "signal handler installed", func() bool {
		_, err := os.Stat(ready)
		return err == nil
	})
	bin := t.TempDir()
	WriteScript(t, filepath.Join(bin, "ps"), "#!/bin/sh\nexit 1\n")
	t.Setenv("PATH", bin)
	if err := StopProcessGroup(cmd.Process.Pid); err == nil {
		t.Fatal("process probe failure was hidden")
	}
	if err := cmd.Wait(); err == nil {
		t.Fatal("signal-ignoring process was not killed")
	}
}

// A test binary that dies without running its cleanup (timeout panic,
// SIGKILL, an aborted agent command) must not orphan its detached providers,
// even while it is an unreaped zombie (a container PID 1 may never reap it).
// A provider launched with only OCMAN_FAKE_TMUX_ENV's environment, which may
// lack PATH, must not blind the watchdog either.
func TestProviderGroupStopsWhenOwnerExits(t *testing.T) {
	for _, tc := range []struct {
		name             string
		reaped, isolated bool
	}{
		{"reaped", true, false},
		{"unreaped", false, false},
		{"unreaped without PATH", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			testProviderGroupStopsWhenOwnerExits(t, tc.reaped, tc.isolated)
		})
	}
}

func testProviderGroupStopsWhenOwnerExits(t *testing.T, reaped, isolated bool) {
	dir := t.TempDir()
	provider := "sleep"
	if isolated {
		env := filepath.Join(dir, "tmux.env")
		if err := os.WriteFile(env, []byte("OCMAN_TEST_NO_PATH=1\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("OCMAN_FAKE_TMUX_ENV", env)
		var err error
		if provider, err = exec.LookPath("sleep"); err != nil {
			t.Fatal(err)
		}
	}
	bin, pids := filepath.Join(dir, "bin"), filepath.Join(dir, "pids")
	InstallProviderTmux(t, bin, pids)
	// A stand-in for the test binary, which the test can kill.
	owner := exec.Command("sleep", "300")
	if err := owner.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = owner.Process.Kill(); _ = owner.Wait() })
	if err := os.WriteFile(filepath.Join(bin, "fake-tmux-owner"), []byte(strconv.Itoa(owner.Process.Pid)), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("OCMAN_FAKE_PROVIDER_PID_DIR", pids)
	launch := exec.Command(filepath.Join(bin, "tmux"), "-L", "x", "-f", "/dev/null", "new-session", "-d", "-s", "orphan", "--", provider, "300")
	if out, err := launch.CombinedOutput(); err != nil {
		t.Fatalf("launch: %v\n%s", err, out)
	}
	data, err := os.ReadFile(filepath.Join(pids, "orphan.pid"))
	if err != nil {
		t.Fatal(err)
	}
	group, _ := strconv.Atoi(string(data))
	if running, err := procgroup.Running(group); err != nil || !running {
		t.Fatalf("provider not running: running=%v err=%v", running, err)
	}

	_ = owner.Process.Kill()
	if reaped {
		_ = owner.Wait()
	} else { // reaped only by the cleanup, after the assertion
		WaitFor(t, 5*time.Second, "owner is an unreaped zombie", func() bool {
			out, err := exec.Command("ps", "-o", "stat=", "-p", strconv.Itoa(owner.Process.Pid)).Output()
			return err == nil && strings.Contains(string(out), "Z")
		})
	}
	WaitFor(t, 5*time.Second, "provider group stopped after its owner exited", func() bool {
		running, err := procgroup.Running(group)
		return err == nil && !running
	})
}

func TestProviderLauncherRejectsUnsafeStop(t *testing.T) {
	dir := t.TempDir()
	InstallProviderTmux(t, dir, dir)
	for _, arg := range []string{"bad-pid", strconv.Itoa(syscall.Getpgrp())} {
		if out, err := exec.Command(filepath.Join(dir, "process-group"), "--stop", arg).CombinedOutput(); err == nil {
			t.Fatalf("accepted stop %q: %s", arg, out)
		}
	}
}
