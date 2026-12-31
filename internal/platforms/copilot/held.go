package copilot

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"github.com/shirou/gopsutil/v4/process"
)

var errOpenElsewhere = errors.New("the session is open in another Copilot process")

func openElsewhere(err error) bool { return errors.Is(err, errOpenElsewhere) }

// checkOpen refuses a session that another Copilot has open.
func checkOpen(root, id string) error {
	if held(root, id) {
		return errOpenElsewhere
	}
	return nil
}

// recheckOpen does the same while Ocman's own Copilot, process pid, has it open.
func recheckOpen(root, id string, pid int) error {
	pids, _ := holders(root, id)
	for _, holder := range pids {
		if !descends(holder, pid) {
			return errOpenElsewhere
		}
	}
	return nil
}

// descends reports whether process pid is ancestor or was started by it, since
// the copilot command can be a launcher.
func descends(pid, ancestor int) bool {
	for range 10 {
		if pid == ancestor {
			return true
		}
		p, err := process.NewProcess(int32(pid))
		if err != nil {
			return false
		}
		parent, err := p.Ppid()
		if err != nil || parent <= 1 {
			return false
		}
		pid = int(parent)
	}
	return false
}

// held takes a session whose directory can't be listed for one that isn't open.
func held(root, id string) bool {
	pids, _ := holders(root, id)
	return len(pids) != 0
}

// holders returns the running Copilots that have the session open. Copilot itself
// lets several processes open a session and mixes their turns. It marks an open
// one with inuse.<pid>.lock and holds a file lock on inuse.<pid>.hold. Neither is
// documented; without them no session counts as open.
func holders(root, id string) (pids []int, err error) {
	dir := sessionDir(root, id)
	files, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	for _, file := range files {
		rest, ok := strings.CutPrefix(file.Name(), "inuse.")
		name, found := strings.CutSuffix(rest, ".lock")
		pid, err := strconv.Atoi(name)
		if !ok || !found || err != nil || pid <= 0 {
			continue
		}
		// The files outlive a process that was killed.
		if err := syscall.Kill(pid, 0); err != nil && !errors.Is(err, syscall.EPERM) {
			continue
		}
		if holdsLock(filepath.Join(dir, "inuse."+name+".hold")) {
			pids = append(pids, pid)
		}
	}
	return pids, nil
}

// holdsLock tells a live owner from an unrelated process that got its old ID.
func holdsLock(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return true // no file to check, so trust the process ID
	}
	defer f.Close()
	return syscall.Flock(int(f.Fd()), syscall.LOCK_SH|syscall.LOCK_NB) != nil
}
