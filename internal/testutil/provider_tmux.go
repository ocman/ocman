package testutil

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// InstallProviderTmux installs a fake tmux whose detached providers each own a
// process group. Cleanup stops descendants even if their supervisor crashed.
func InstallProviderTmux(t testing.TB, bin, pids string) {
	t.Helper()
	_, source, _, _ := runtime.Caller(0)
	fixtures := filepath.Join(filepath.Dir(source), "testdata")
	groupLauncherOnce.Do(func() {
		dir, err := os.MkdirTemp("", "provider-group-build-")
		if err != nil {
			groupLauncherErr = err
			return
		}
		defer os.RemoveAll(dir)
		binary := filepath.Join(dir, "process-group")
		cmd := exec.Command("go", "build", "-o", binary, filepath.Join(fixtures, "processgroup"))
		cmd.Env = groupLauncherEnv
		if out, err := cmd.CombinedOutput(); err != nil {
			groupLauncherErr = fmt.Errorf("build process-group launcher: %w\n%s", err, out)
			return
		}
		groupLauncher, groupLauncherErr = os.ReadFile(binary)
	})
	if groupLauncherErr != nil {
		t.Fatal(groupLauncherErr)
	}
	for _, dir := range []string{bin, pids} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	launcher := filepath.Join(bin, "process-group")
	if err := os.WriteFile(launcher, groupLauncher, 0o700); err != nil {
		t.Fatal(err)
	}
	WarmExecutable(t, launcher)
	// The launcher's watchdog stops each provider group once this process is
	// gone, so a test binary that dies before its cleanup (timeout panic,
	// SIGKILL) orphans nothing. Code under test may run in a child process
	// with its own environment, so the owner is a file beside the launcher.
	// So is the absolute ps the watchdog probes with: a provider launched with
	// OCMAN_FAKE_TMUX_ENV's environment may have no PATH.
	if watchdogPS == "" {
		t.Fatal("ps not found on PATH: the provider watchdog needs it")
	}
	for name, value := range map[string]string{ownerFile: strconv.Itoa(os.Getpid()), psFile: watchdogPS} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte(value), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	script, err := os.ReadFile(filepath.Join(fixtures, "provider-tmux"))
	if err != nil {
		t.Fatal(err)
	}
	WriteScript(t, filepath.Join(bin, "tmux"), string(script))
	t.Cleanup(func() {
		var paths []string
		for _, pattern := range []string{"*.pid", filepath.Join("groups", "*.pid")} {
			matches, err := filepath.Glob(filepath.Join(pids, pattern))
			if err != nil {
				t.Error(err)
			}
			paths = append(paths, matches...)
		}
		stopped := map[int]bool{}
		for _, path := range paths {
			data, err := os.ReadFile(path)
			if err != nil {
				t.Error(err)
				continue
			}
			pid, err := strconv.Atoi(string(data))
			if err != nil {
				t.Errorf("invalid provider PID in %s: %v", path, err)
				continue
			}
			if stopped[pid] {
				continue
			}
			stopped[pid] = true
			if err := StopProcessGroup(pid); err != nil {
				t.Errorf("stop test provider %s: %v", path, err)
			}
		}
	})
}

// StopProcessGroup stops only a private test process group, with bounded
// escalation. Zombies count as exited: container PID 1 may not reap orphans.
func StopProcessGroup(pid int) error {
	if pid <= 1 || pid == syscall.Getpgrp() {
		return fmt.Errorf("refusing unsafe process group %d", pid)
	}
	for _, signal := range []syscall.Signal{syscall.SIGTERM, syscall.SIGKILL} {
		if err := syscall.Kill(-pid, signal); errors.Is(err, syscall.ESRCH) {
			return nil
		} else if err != nil {
			// macOS can return EPERM for a group containing only zombies.
			if running, probeErr := processGroupRunning(pid); probeErr == nil && !running {
				return nil
			}
			return err
		}
		deadline := time.Now().Add(time.Second)
		for {
			running, err := processGroupRunning(pid)
			if err != nil {
				_ = syscall.Kill(-pid, syscall.SIGKILL)
				return err
			}
			if !running {
				return nil
			}
			if time.Now().After(deadline) {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	return fmt.Errorf("process group %d did not exit", pid)
}

func processGroupRunning(pid int) (bool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "ps", "-axo", "pgid=,stat=").Output()
	if err != nil {
		return false, fmt.Errorf("checking test process group: %w", err)
	}
	for line := range strings.SplitSeq(string(out), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 2 && fields[0] == strconv.Itoa(pid) && !strings.HasPrefix(fields[1], "Z") {
			return true, nil
		}
	}
	return false, nil
}

// Beside the launcher, ownerFile holds the PID of the test process whose exit
// stops every provider group it launched, and psFile the absolute ps its
// watchdog probes with. Neither is *.pid: bin may double as the pid directory.
const (
	ownerFile = "fake-tmux-owner"
	psFile    = "fake-tmux-ps"
)

// watchdogPS is resolved before any test can change PATH.
var watchdogPS = func() string { path, _ := exec.LookPath("ps"); return path }()

// WatchOwner kills process group group once owner has exited, probing with
// the absolute ps. It is the launcher's watchdog and runs inside the group,
// so stopping the group also ends it.
func WatchOwner(owner, group int, ps string) {
	for ownerRunning(owner, ps) {
		time.Sleep(200 * time.Millisecond)
	}
	_ = syscall.Kill(-group, syscall.SIGKILL)
}

// ownerRunning reports whether pid is still executing. An exited owner may
// stay an unreaped zombie (a container PID 1 may never reap it), which a zero
// signal still reaches, so the process state decides. An inconclusive probe
// counts as running: the next poll retries.
func ownerRunning(pid int, ps string) bool {
	if errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) { // EPERM: still exists
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, ps, "-o", "stat=", "-p", strconv.Itoa(pid)).Output()
	return err != nil || !strings.HasPrefix(strings.TrimSpace(string(out)), "Z")
}

var (
	groupLauncherOnce sync.Once
	groupLauncher     []byte
	groupLauncherErr  error
	groupLauncherEnv  = os.Environ() // capture before a test changes HOME or PATH
)
