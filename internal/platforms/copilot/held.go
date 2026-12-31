package copilot

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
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

// held reports whether a running Copilot has the session open. Copilot itself
// lets several processes open a session and mixes their turns. It marks an open
// one with inuse.<pid>.lock and holds a file lock on inuse.<pid>.hold. Neither is
// documented; without them no session counts as open.
func held(root, id string) bool {
	dir := sessionDir(root, id)
	files, err := os.ReadDir(dir)
	if err != nil {
		return false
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
			return true
		}
	}
	return false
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
