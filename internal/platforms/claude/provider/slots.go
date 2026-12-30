package claudeprovider

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	log "github.com/sirupsen/logrus"
)

// The child cap is machine-wide (spike §1, AD-3), while each project has its
// own supervisor. Options.SlotDir holds one lock file per slot: a running
// child holds a slot's flock until it is stopped or reaped. A supervisor that
// finds every slot taken and has no idle child of its own holds a wait-* lock
// file; supervisors with idle children evict one when they see it.

const slotPoll = 200 * time.Millisecond

// HelperProcs bounds the short one-shot claude calls (initialize probes for
// catalogs and the account, the Claude judge, worktree naming) machine-wide.
// They have their own slots beside the MaxProcs pooled children: a judge
// must never wait behind sessions that wait on its verdict.
const HelperProcs = 2

// trySlot takes the first free prefix-N lock under dir. Contention is
// (nil, false, nil); any other failure is a persistent I/O error the caller
// must surface rather than wait on forever.
func trySlot(dir, prefix string, n int) (func(), bool, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, false, fmt.Errorf("claude process slots: %w", err)
	}
	for i := range n {
		f, err := os.OpenFile(filepath.Join(dir, fmt.Sprintf("%s-%d", prefix, i)), os.O_CREATE|os.O_RDWR, 0o600)
		if err != nil {
			return nil, false, fmt.Errorf("claude process slots: %w", err)
		}
		if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
			_ = f.Close()
			if errors.Is(err, syscall.EWOULDBLOCK) {
				continue
			}
			return nil, false, fmt.Errorf("claude process slots: %w", err)
		}
		return func() { _ = f.Close() }, true, nil
	}
	return nil, false, nil
}

// takeSlotLocked reserves a slot for a new child; release is idempotent.
func (l *live) takeSlotLocked() (release func(), ok bool, err error) {
	if l.opts.SlotDir == "" {
		return func() {}, l.children < l.opts.MaxProcs, nil
	}
	return trySlot(l.opts.SlotDir, "slot", l.opts.MaxProcs)
}

// HelperSlot waits for one of the HelperProcs helper slots under dir (empty
// dir: unbounded) until ctx ends; the caller runs its claude call, then
// releases. A slot directory that cannot be used is an error, not a wait.
func HelperSlot(ctx context.Context, dir string) (release func(), err error) {
	return waitSlot(ctx, dir, "helper", HelperProcs)
}

func waitSlot(ctx context.Context, dir, prefix string, n int) (release func(), err error) {
	if dir == "" {
		return func() {}, nil
	}
	for {
		release, ok, err := trySlot(dir, prefix, n)
		if err != nil || ok {
			return release, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(slotPoll):
		}
	}
}

// waitSlotLocked blocks until a slot may have been freed. With machine slots
// it announces the wait and polls, since another process frees the slot.
func (l *live) waitSlotLocked(ctx context.Context, waiter **slotWaiter) error {
	if l.opts.SlotDir == "" {
		l.slots.Wait()
		return nil
	}
	if *waiter == nil {
		w, err := prepareSlotWaiter(l.opts.SlotDir)
		if err != nil {
			return err
		}
		if err := w.publish(); err != nil {
			dropWaiter(w)
			return err
		}
		*waiter = w
	}
	l.mu.Unlock()
	select {
	case <-ctx.Done():
	case <-time.After(slotPoll):
	}
	l.mu.Lock()
	return nil
}

type slotWaiter struct {
	file *os.File
	path string
}

func prepareSlotWaiter(dir string) (*slotWaiter, error) {
	// Stale scans only inspect wait-*. Keep the inode private until locked.
	f, err := os.CreateTemp(dir, ".wait-")
	if err != nil {
		return nil, fmt.Errorf("claude slot waiter: %w", err)
	}
	return &slotWaiter{file: f, path: f.Name()}, nil
}

func (w *slotWaiter) publish() error {
	if err := syscall.Flock(int(w.file.Fd()), syscall.LOCK_EX); err != nil {
		return fmt.Errorf("claude slot waiter lock: %w", err)
	}
	path := filepath.Join(filepath.Dir(w.path), strings.TrimPrefix(filepath.Base(w.path), "."))
	if err := os.Rename(w.path, path); err != nil {
		return fmt.Errorf("claude slot waiter publish: %w", err)
	}
	w.path = path // cleanup must unlink the public name, not file.Name()
	return nil
}

func dropWaiter(w *slotWaiter) {
	if w != nil {
		_ = os.Remove(w.path)
		_ = w.file.Close()
	}
}

// othersWaiting reports a live waiter; stale files of exited waiters are removed.
func othersWaiting(dir string) bool {
	_, waiting := longestWait(dir)
	return waiting
}

// longestWait is how long the oldest live waiter has waited. Files of exited
// waiters are removed.
func longestWait(dir string) (waited time.Duration, waiting bool) {
	paths, _ := filepath.Glob(filepath.Join(dir, "wait-*"))
	for _, path := range paths {
		f, err := os.Open(path)
		if err != nil {
			continue
		}
		busy := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil
		if !busy {
			_ = os.Remove(path)
		} else if info, err := f.Stat(); err == nil {
			waited = max(waited, time.Since(info.ModTime()))
		}
		_ = f.Close()
		waiting = waiting || busy
	}
	return waited, waiting
}

// scheduleGrace is how long a waiter must have waited before a child holding
// schedules gives way. It outlasts a plain child's forced stop (stopLocked),
// so another project's idle child can free its slot first.
const scheduleGrace = 12 * time.Second

// evictLocked stops one idle child to free its slot. A child holding schedules
// is stopped only when scheduled is set, no plain idle child is left here and
// none is still exiting: stopping it ends them, but never yielding would block
// every other session once the pool is full of them.
func (l *live) evictLocked(scheduled bool) bool {
	var last *proc
	for _, p := range l.procs {
		switch {
		case p.busy || len(p.tasks) > 0:
		case len(p.schedules) > 0:
			last = p
		default:
			l.stopLocked(p)
			return true
		}
	}
	if last == nil || !scheduled || len(l.retiring) > 0 {
		return false
	}
	if l.opts.SlotDir != "" {
		done := l.claimScheduledLocked()
		if done == nil {
			return false
		}
		defer done()
	}
	log.WithFields(log.Fields{"native_session_id": last.id, "schedules": len(last.schedules)}).
		Warn("claude: ending a session's schedules to free a process slot")
	l.stopLocked(last)
	return true
}

// The yield lock tells supervisors whether another one is already freeing a
// slot. It is shared by those with a plain idle child or one still exiting, and
// exclusive to the one ending schedules, until that child has exited.
func (l *live) lockYield(how int) *os.File {
	f, _ := l.lockSlots("yield", how)
	return f
}

// lockSlots locks a coordination file of the slot directory without waiting. The
// file is nil when another supervisor holds a conflicting lock.
func (l *live) lockSlots(name string, how int) (*os.File, error) {
	f, err := os.OpenFile(filepath.Join(l.opts.SlotDir, name), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("claude process slots: %w", err)
	}
	if err := syscall.Flock(int(f.Fd()), how|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, nil
		}
		return nil, fmt.Errorf("claude process slots: %w", err)
	}
	return f, nil
}

// admitLocked is takeSlotLocked for a turn that may be waiting. Taking the slot
// and withdrawing the wait file are one step to whoever decides about schedules.
func (l *live) admitLocked(waiter **slotWaiter) (release func(), ok bool, err error) {
	if *waiter == nil {
		return l.takeSlotLocked()
	}
	admit, err := l.lockSlots("admit", syscall.LOCK_SH)
	if admit == nil {
		return nil, false, err // polled again
	}
	defer func() { _ = admit.Close() }()
	if release, ok, err = l.takeSlotLocked(); ok {
		dropWaiter(*waiter)
		*waiter = nil
	}
	return release, ok, err
}

// claimYieldLocked takes or drops this supervisor's share of the yield lock. A
// claim refused because schedules are ending elsewhere is retried by yieldSlots.
func (l *live) claimYieldLocked() {
	if l.opts.SlotDir == "" || l.ctx.Err() != nil {
		return
	}
	yielding := len(l.retiring) > 0
	for _, p := range l.procs {
		yielding = yielding || (!p.busy && len(p.tasks)+len(p.schedules) == 0)
	}
	switch {
	case !yielding:
		l.dropYieldLocked()
	case l.yield == nil:
		l.yield = l.lockYield(syscall.LOCK_SH)
	}
}

func (l *live) dropYieldLocked() {
	if l.yield != nil {
		_ = l.yield.Close()
		l.yield = nil
	}
}

// claimScheduledLocked returns nil unless a schedule must end for a waiter: no
// supervisor is freeing a slot, none is free, and a waiter's grace has passed.
// Until done is called no waiter can take a slot, so that this stays true.
func (l *live) claimScheduledLocked() (done func()) {
	l.claimYieldLocked()
	if l.yield != nil {
		return nil
	}
	if l.yield = l.lockYield(syscall.LOCK_EX); l.yield == nil {
		return nil
	}
	if admit, _ := l.lockSlots("admit", syscall.LOCK_EX); admit != nil {
		release, free, err := l.takeSlotLocked()
		if free {
			release()
		}
		waited, _ := longestWait(l.opts.SlotDir)
		if !free && err == nil && waited >= l.scheduleGrace() {
			return func() { _ = admit.Close() }
		}
		_ = admit.Close()
	}
	l.dropYieldLocked()
	return nil
}

func (l *live) scheduleGrace() time.Duration { return cmp.Or(l.opts.scheduleGrace, scheduleGrace) }

// yieldSlots evicts one idle child whenever another supervisor waits for a slot.
func (l *live) yieldSlots(ctx context.Context) {
	if l.opts.SlotDir == "" {
		return
	}
	ticker := time.NewTicker(slotPoll)
	defer ticker.Stop()
	defer func() { l.mu.Lock(); defer l.mu.Unlock(); l.dropYieldLocked() }()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		l.mu.Lock()
		l.claimYieldLocked()
		idle := false
		for _, p := range l.procs {
			idle = idle || (!p.busy && len(p.tasks) == 0)
		}
		idle = idle && !l.exitingLocked()
		l.mu.Unlock()
		if !idle {
			continue
		}
		waited, waiting := longestWait(l.opts.SlotDir)
		if !waiting {
			continue
		}
		l.mu.Lock()
		l.evictLocked(waited >= l.scheduleGrace())
		l.mu.Unlock()
	}
}
