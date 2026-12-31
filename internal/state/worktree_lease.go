package state

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
)

// WorktreeScope says which checkouts and sessions a lease is about. Leases with
// unrelated scopes don't wait for each other. The zero value is related to
// everything, so work that cannot name its target waits for every removal.
type WorktreeScope struct {
	owner    string
	dirs     []string // folded alternatives for one directory
	sessions []string
}

// canonicalSessionPrefix marks IDs that name one session on every platform.
const canonicalSessionPrefix = "ocm_"

// SessionScope covers work on one session. Any other kind of ID can be an alias
// for a session a removal knows by its canonical ID, so it covers everything.
func SessionScope(id string) WorktreeScope {
	if !strings.HasPrefix(id, canonicalSessionPrefix) {
		return WorktreeScope{}
	}
	return WorktreeScope{sessions: []string{id}}
}

// DirectoryScope covers a directory with everything in it, and the sessions
// known to use it. Only this machine's paths can be resolved; one that cannot be
// covers everything.
func DirectoryScope(owner, dir string, sessions ...string) WorktreeScope {
	if !filepath.IsAbs(dir) {
		return WorktreeScope{}
	}
	scope := WorktreeScope{owner: NormalizeRemoteID(owner), dirs: []string{foldPath(dir)}, sessions: sessions}
	if scope.owner == LocalRemoteID {
		resolved, ok := resolveExisting(dir)
		if !ok {
			return WorktreeScope{}
		}
		if folded := foldPath(resolved); folded != scope.dirs[0] {
			scope.dirs = append(scope.dirs, folded)
		}
	}
	return scope
}

// foldPath ignores case, because many file systems do. Where case matters, the
// cost is an unneeded wait.
func foldPath(path string) string { return strings.ToLower(filepath.Clean(path)) }

// resolveExisting resolves symlinks in the part of path that exists.
func resolveExisting(path string) (string, bool) {
	rest := ""
	for path = filepath.Clean(path); ; path = filepath.Dir(path) {
		resolved, err := filepath.EvalSymlinks(path)
		if err == nil {
			return filepath.Join(resolved, rest), true
		}
		if !errors.Is(err, fs.ErrNotExist) || path == filepath.Dir(path) {
			return "", false
		}
		// Something is there, so it is a link to nowhere, or it just appeared.
		if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
			return "", false
		}
		rest = filepath.Join(filepath.Base(path), rest)
	}
}

func insidePath(root, path string) bool {
	return path == root || strings.HasPrefix(path, strings.TrimSuffix(root, "/")+"/")
}

func (s WorktreeScope) everything() bool { return len(s.dirs) == 0 && len(s.sessions) == 0 }

func (s WorktreeScope) overlaps(o WorktreeScope) bool {
	if s.everything() || o.everything() {
		return true
	}
	for _, id := range s.sessions {
		if slices.Contains(o.sessions, id) {
			return true
		}
	}
	return s.owner == o.owner && slices.ContainsFunc(s.dirs, func(a string) bool {
		return slices.ContainsFunc(o.dirs, func(b string) bool { return insidePath(a, b) || insidePath(b, a) })
	})
}

// covers reports whether everything in o is part of s.
func (s WorktreeScope) covers(o WorktreeScope) bool {
	if s.everything() || o.everything() {
		return s.everything()
	}
	for _, id := range o.sessions {
		if !slices.Contains(s.sessions, id) {
			return false
		}
	}
	return len(o.dirs) == 0 || s.owner == o.owner && slices.ContainsFunc(s.dirs, func(root string) bool {
		return insidePath(root, o.dirs[0])
	})
}

type worktreeLeaseKey struct{}

type worktreeLease struct {
	db        *DB
	parent    *worktreeLease
	scope     WorktreeScope
	active    atomic.Bool
	exclusive bool
}

// worktreeLeases lets activity share a scope and maintenance have it alone.
type worktreeLeases struct {
	mu      sync.Mutex
	held    map[*worktreeLease]struct{}
	waiting map[*worktreeLease]struct{} // maintenance that holds back new activity
	changed chan struct{}               // closed on the next release
}

// try takes the lease, or returns what to wait for before trying again.
func (l *worktreeLeases) try(lease *worktreeLease, nested bool) <-chan struct{} {
	l.mu.Lock()
	defer l.mu.Unlock()
	blocked := false
	for other := range l.held {
		blocked = blocked || (lease.exclusive || other.exclusive) && lease.scope.overlaps(other.scope)
	}
	// Maintenance may be waiting for the lease that nested activity already
	// holds, so that must not wait in turn.
	if !lease.exclusive && !nested {
		for other := range l.waiting {
			blocked = blocked || lease.scope.overlaps(other.scope)
		}
	}
	if blocked {
		if l.changed == nil {
			l.changed = make(chan struct{})
		}
		return l.changed
	}
	if l.held == nil {
		l.held = map[*worktreeLease]struct{}{}
	}
	l.held[lease] = struct{}{}
	lease.active.Store(true)
	delete(l.waiting, lease)
	return nil
}

func (l *worktreeLeases) announce(lease *worktreeLease) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.waiting == nil {
		l.waiting = map[*worktreeLease]struct{}{}
	}
	l.waiting[lease] = struct{}{}
}

func (l *worktreeLeases) release(lease *worktreeLease) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !lease.active.CompareAndSwap(true, false) {
		return
	}
	delete(l.held, lease)
	if l.changed != nil {
		close(l.changed)
		l.changed = nil
	}
}

// worktreeLeaseFor returns a new lease to take, or nil when ctx already holds
// one that is enough. An exclusive holder never waits for its own nested work.
func (d *DB) worktreeLeaseFor(ctx context.Context, scope WorktreeScope, exclusive bool) (lease *worktreeLease, nested bool) {
	parent, _ := ctx.Value(worktreeLeaseKey{}).(*worktreeLease)
	for l := parent; l != nil; l = l.parent {
		if l.db != d || !l.active.Load() {
			continue
		}
		if l.exclusive || !exclusive && l.scope.covers(scope) {
			return nil, true
		}
		nested = true
	}
	return &worktreeLease{db: d, parent: parent, scope: scope, exclusive: exclusive}, nested
}

func (d *DB) holdWorktreeLease(ctx context.Context, lease *worktreeLease) (context.Context, func()) {
	return context.WithValue(ctx, worktreeLeaseKey{}, lease), func() { d.worktreeLeases.release(lease) }
}

// WorktreeActivity keeps maintenance of the scope out while a mutation is
// admitted. Propagate the returned context through nested mutations: they join
// this lease, or take a further one when they reach outside its scope.
func (d *DB) WorktreeActivity(ctx context.Context, scope WorktreeScope) (context.Context, func()) {
	if d == nil {
		return ctx, func() {}
	}
	lease, nested := d.worktreeLeaseFor(ctx, scope, false)
	if lease == nil {
		return ctx, func() {}
	}
	for wait := d.worktreeLeases.try(lease, nested); wait != nil; wait = d.worktreeLeases.try(lease, nested) {
		<-wait
	}
	return d.holdWorktreeLease(ctx, lease)
}

// WorktreeMaintenance keeps session, terminal and archive changes of the scope
// out until the safety checks and checkout removal have completed. The scope
// names the sessions known to use the checkout. The caller must check, while
// holding the lease, that no other session uses it.
func (d *DB) WorktreeMaintenance(ctx context.Context, scope WorktreeScope) (context.Context, func()) {
	if d == nil {
		return ctx, func() {}
	}
	lease, nested := d.worktreeLeaseFor(ctx, scope, true)
	if lease == nil {
		return ctx, func() {}
	}
	d.worktreeLeases.announce(lease)
	for wait := d.worktreeLeases.try(lease, nested); wait != nil; wait = d.worktreeLeases.try(lease, nested) {
		<-wait
	}
	return d.holdWorktreeLease(ctx, lease)
}

// TryWorktreeMaintenance is WorktreeMaintenance for callers that can do without
// it: it gives up when ctx ends and never blocks new activity while waiting.
func (d *DB) TryWorktreeMaintenance(ctx context.Context, scope WorktreeScope) (context.Context, func(), error) {
	if d == nil {
		return ctx, func() {}, nil
	}
	lease, nested := d.worktreeLeaseFor(ctx, scope, true)
	if lease == nil {
		return ctx, func() {}, nil
	}
	for wait := d.worktreeLeases.try(lease, nested); wait != nil; wait = d.worktreeLeases.try(lease, nested) {
		select {
		case <-ctx.Done():
			return ctx, nil, ctx.Err()
		case <-wait:
		}
	}
	leaseCtx, release := d.holdWorktreeLease(ctx, lease)
	return leaseCtx, release, nil
}
