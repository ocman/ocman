// Command processgroup execs a test provider in its own process group, so the
// fake tmux can stop the whole session rather than orphaning its agent children.
package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"github.com/ocman/ocman/internal/testutil"
)

func main() {
	if len(os.Args) == 1 { // warm up the executable before runtime deadlines
		return
	}
	var err error
	if os.Args[1] == "--watch" && len(os.Args) == 5 {
		owner, oerr := strconv.Atoi(os.Args[2])
		group, gerr := strconv.Atoi(os.Args[3])
		ps := os.Args[4]
		if oerr != nil || gerr != nil || owner <= 1 || group <= 1 || !filepath.IsAbs(ps) {
			fmt.Fprintln(os.Stderr, "invalid --watch arguments")
			os.Exit(1)
		}
		testutil.WatchOwner(owner, group, ps)
		return
	} else if os.Args[1] == "--stop" && len(os.Args) == 3 {
		var pid int
		pid, err = strconv.Atoi(os.Args[2])
		if err == nil {
			err = testutil.StopProcessGroup(pid)
		}
	} else {
		args := os.Args[1:]
		var pidFile string
		if len(args) > 2 && args[0] == "--pid-file" {
			pidFile, args = args[1], args[2:]
		}
		var binary string
		binary, err = exec.LookPath(args[0])
		if err == nil {
			err = syscall.Setpgid(0, 0)
		}
		if err == nil && pidFile != "" {
			groups := filepath.Join(filepath.Dir(pidFile), "groups")
			pid := strconv.Itoa(os.Getpid())
			err = os.MkdirAll(groups, 0o700)
			if err == nil {
				// Keep immutable cleanup ownership even if the session name is reused.
				err = os.WriteFile(filepath.Join(groups, pid+".pid"), []byte(pid), 0o600)
			}
			if err == nil {
				err = os.WriteFile(pidFile, []byte(pid), 0o600)
			}
		}
		if err == nil {
			err = startWatchdog()
		}
		if err == nil {
			err = syscall.Exec(binary, args, os.Environ())
		}
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// startWatchdog starts, inside this new group, a watcher that stops the
// group once the test process named in fake-tmux-owner beside this launcher
// exits, probing with the absolute ps in fake-tmux-ps (this environment may
// have no PATH). Without the owner file (a launcher used outside
// InstallProviderTmux) it does nothing.
func startWatchdog() error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	dir := filepath.Dir(self)
	owner, err := os.ReadFile(filepath.Join(dir, "fake-tmux-owner"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	ps, err := os.ReadFile(filepath.Join(dir, "fake-tmux-ps"))
	if err != nil {
		return err
	}
	watch := exec.Command(self, "--watch", strings.TrimSpace(string(owner)), strconv.Itoa(os.Getpid()), strings.TrimSpace(string(ps)))
	if err := watch.Start(); err != nil {
		return err
	}
	return watch.Process.Release()
}
