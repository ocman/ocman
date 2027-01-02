package claudeprovider

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"syscall"
)

// Ownership (claude-sessions.json) is shared by the browsing supervisor and
// every project supervisor (AD-3): each one drives only its own sessions,
// but all of them list, title and route every session ocman launched.
// Writers serialize on an flock and replace the file atomically; readers
// reread the shared snapshot so reused inodes or coarse mtimes cannot hide writes,
// and decode it only when its content changed.

// syncOwnedLocked reloads ownership written by another supervisor.
func (l *live) syncOwnedLocked() {
	if l.opts.StatePath == "" {
		return
	}
	testHook("sync-owned", "")
	data, err := os.ReadFile(l.opts.StatePath)
	if err != nil {
		return
	}
	// Comparing content, not file metadata, still notices every write.
	if l.ownedData != nil && bytes.Equal(data, l.ownedData) {
		return
	}
	owned := map[string]*owned{}
	if json.Unmarshal(data, &owned) == nil {
		l.owned, l.ownedData = owned, data
	}
}

// updateOwnedLocked applies change to the latest ownership under the
// cross-process lock and persists it, so a concurrent supervisor's write is
// never lost and a restarted ocman keeps driving its sessions. It never
// writes without the lock, and a failure leaves memory as it was on disk.
func (l *live) updateOwnedLocked(change func()) error {
	path := l.opts.StatePath
	if path == "" {
		change()
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("session ownership: %w", err)
	}
	lock, err := os.OpenFile(path+".lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return fmt.Errorf("session ownership lock: %w", err)
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		return fmt.Errorf("session ownership lock: %w", err)
	}
	defer func() { _ = syscall.Flock(int(lock.Fd()), syscall.LOCK_UN) }()
	latest := map[string]*owned{}
	_, err = os.Stat(path)
	switch {
	case err == nil:
		data, err := os.ReadFile(path)
		if err == nil {
			err = json.Unmarshal(data, &latest)
		}
		if err != nil {
			return fmt.Errorf("session ownership %s: %w", path, err)
		}
	case !errors.Is(err, fs.ErrNotExist):
		return fmt.Errorf("session ownership: %w", err)
	}
	// change runs on a private copy: memory follows only a durable write.
	l.owned, l.ownedData = latest, nil
	data, _ := json.Marshal(latest)
	change()
	updated, _ := json.Marshal(l.owned)
	tmp := path + ".tmp"
	err = os.WriteFile(tmp, updated, 0o600)
	if err == nil {
		err = os.Rename(tmp, path)
	}
	if err != nil {
		l.owned = map[string]*owned{}
		_ = json.Unmarshal(data, &l.owned)
		return fmt.Errorf("saving session ownership: %w", err)
	}
	return nil
}

// OwnedDirectory reports the directory of a session ocman launched or adopted,
// read from statePath. Such sessions route to their project supervisor.
func OwnedDirectory(statePath, id string) (string, bool) {
	o, ok := readOwnedSession(statePath, id)
	return o.Directory, ok
}

// OwnedProjectRoot identifies the supervisor that owns a launched/adopted
// session. Knowing a transcript from a shared index is not live ownership.
// The bool still reports ownership for legacy records without a project root.
func OwnedProjectRoot(statePath, id string) (string, bool) {
	o, ok := readOwnedSession(statePath, id)
	return o.ProjectRoot, ok
}

// ownedSnapshot is one decoded ownership file. Neither field changes after it
// is stored, so lookups share it without a lock.
type ownedSnapshot struct {
	data     []byte
	sessions map[string]owned
}

// ownedSnapshots holds the last decoded snapshot per ownership file.
var ownedSnapshots sync.Map // string -> *ownedSnapshot

// ForgetOwnership releases the decoded snapshot of a closed connection. A later
// lookup decodes the file again.
func ForgetOwnership(statePath string) { ownedSnapshots.Delete(statePath) }

// readOwnedSession looks up one session. The sidebar asks for every live
// session twice a second, so unchanged ownership is compared, not decoded.
func readOwnedSession(statePath, id string) (owned, bool) {
	if cached, ok := ownedSnapshots.Load(statePath); ok {
		snapshot := cached.(*ownedSnapshot)
		if fileEquals(statePath, snapshot.data) {
			o, ok := snapshot.sessions[id]
			return o, ok
		}
	}
	data, err := os.ReadFile(statePath)
	if err != nil {
		return owned{}, false
	}
	snapshot := &ownedSnapshot{data: data}
	if json.Unmarshal(data, &snapshot.sessions) != nil {
		return owned{}, false
	}
	ownedSnapshots.Store(statePath, snapshot)
	o, ok := snapshot.sessions[id]
	return o, ok
}

// compareBuffers keeps fileEquals from allocating on every lookup.
var compareBuffers = sync.Pool{New: func() any { return new([64 << 10]byte) }}

// fileEquals reports whether the file holds exactly want. It reads the content
// because reused inodes or coarse mtimes can hide a write.
func fileEquals(path string, want []byte) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	buf := compareBuffers.Get().(*[64 << 10]byte)
	defer compareBuffers.Put(buf)
	for {
		n, err := f.Read(buf[:])
		if n > len(want) || !bytes.Equal(buf[:n], want[:n]) {
			return false
		}
		want = want[n:]
		if err != nil {
			return errors.Is(err, io.EOF) && len(want) == 0
		}
	}
}

// selectEffort returns the effort a turn runs at and stores a new choice for
// later turns that preserve it. Call it in admission order, once the turn is
// admitted, so a rejected or cancelled turn never changes a later one.
func (l *live) selectEffort(id, effort string, keep bool, w *waitTicket) (string, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if w.cancelled {
		return "", errAborted
	}
	o := l.owned[id]
	if o == nil {
		return "", errReadOnly
	}
	if keep || effort == o.Effort {
		return o.Effort, nil
	}
	return effort, l.updateOwnedLocked(func() {
		if o := l.owned[id]; o != nil {
			o.Effort = effort
		}
	})
}
