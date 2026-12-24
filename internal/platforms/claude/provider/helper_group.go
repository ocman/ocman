package claudeprovider

import (
	"errors"
	"sync"
	"syscall"
	"time"

	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/procgroup"
)

// groupTimeout bounds how long a helper waits for its processes to disappear.
const groupTimeout = 2 * time.Second

// signalGroup and groupRunning are replaced in tests to play a process that
// will not go away.
var (
	signalGroup  = func(group int, signal syscall.Signal) error { return syscall.Kill(-group, signal) }
	groupRunning = procgroup.Running
)

// groupGone signals the group and reports whether nothing in it executes any
// more. An unreaped zombie holds no resources; a failed look counts as running.
func groupGone(group int, signal syscall.Signal) bool {
	if errors.Is(signalGroup(group, signal), syscall.ESRCH) {
		return true
	}
	running, err := groupRunning(group)
	return err == nil && !running
}

// endGroup kills what is left of a process group whose leader exited and
// reports whether all of it stopped.
func endGroup(group int) bool {
	for deadline := time.Now().Add(groupTimeout); ; time.Sleep(20 * time.Millisecond) {
		if groupGone(group, syscall.SIGKILL) {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
	}
}

// lingeringGroups holds killed helpers whose processes are still there. They
// keep their slot, so a machine never runs more than its share.
type lingeringGroups struct {
	mu  sync.Mutex
	ids map[string]bool
}

var lingering = lingeringGroups{ids: map[string]bool{}}

func (l *lingeringGroups) add(id string, group int, release func()) {
	l.mu.Lock()
	l.ids[id] = true
	l.mu.Unlock()
	go func() {
		// Only look: by now the number could belong to someone else.
		for !groupGone(group, 0) {
			time.Sleep(time.Second)
		}
		release()
		l.mu.Lock()
		delete(l.ids, id)
		l.mu.Unlock()
	}()
}

// CleanToolFreeHelper confirms that the helper's processes are gone. It never
// saves a session, so there is nothing else to remove.
func CleanToolFreeHelper(id string) error {
	lingering.mu.Lock()
	defer lingering.mu.Unlock()
	if lingering.ids[id] {
		return platforms.ErrHelperNotCleaned
	}
	return nil
}
