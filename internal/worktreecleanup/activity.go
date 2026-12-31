package worktreecleanup

import (
	"context"
	"fmt"

	"github.com/ocman/ocman/internal/hostsvc"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/state"
)

// BeginSession is called only for explicit mutations, never browsing/polling.
// The returned lease spans delivery so cleanup cannot race an admitted turn.
func (m *Module) BeginSession(ctx context.Context, p platforms.Platform, id string) (context.Context, func(), error) {
	if m.d.Store == nil {
		return ctx, func() {}, nil
	}
	ctx, release := m.d.Store.WorktreeActivity(ctx, state.SessionScope(id))
	if err := m.touch(ctx, state.Key{Platform: string(p.ID()), SessionID: id}); err != nil {
		release()
		return ctx, nil, err
	}
	owner, _ := platforms.SplitPlatformID(string(p.ID()))
	owner = state.NormalizeRemoteID(owner)
	var pending bool
	err := m.d.Store.ReadOnlySQL().QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM worktree_cleanup_checkout WHERE owner = ?)`, owner).Scan(&pending)
	if err != nil {
		release()
		return ctx, nil, err
	}
	if !pending {
		return ctx, release, nil
	}
	// Only the directory is needed. A conversation read fails while a new
	// session's history is still importing, which would refuse its first message.
	session, err := platforms.ReadSessionMetadata(ctx, p, id)
	if err == nil && session != nil {
		// Cleanup knows a session by its latest directory, which can differ from
		// the one it resumes in. Wait for a removal of that one too.
		directoryCtx, releaseDirectory := m.d.Store.WorktreeActivity(ctx, state.DirectoryScope(owner, session.Directory))
		releaseSession := release
		ctx, release = directoryCtx, func() { releaseDirectory(); releaseSession() }
		err = m.restore(ctx, owner, session.Directory)
	} else if err == nil {
		err = fmt.Errorf("cannot resolve session checkout for recovery")
	}
	if err != nil {
		release()
		return ctx, nil, err
	}
	return ctx, release, nil
}

// BeginDirectory protects host-side launches/terminals and renews the checkout's
// grace period without reading session history. Restoring never creates a session.
func (m *Module) BeginDirectory(ctx context.Context, dir string) (context.Context, func(), error) {
	return m.BeginOwnerDirectory(ctx, state.LocalRemoteID, dir)
}

func (m *Module) BeginOwnerDirectory(ctx context.Context, owner, dir string) (context.Context, func(), error) {
	owner = state.NormalizeRemoteID(owner)
	if checkout := managedCheckout(dir); checkout != "" {
		dir = checkout
	}
	if m.d.Store == nil {
		return ctx, func() {}, nil
	}
	ctx, release := m.d.Store.WorktreeActivity(ctx, state.DirectoryScope(owner, dir))
	if err := m.restore(ctx, owner, dir); err != nil {
		release()
		return ctx, nil, err
	}
	if err := m.touchDirectory(ctx, owner, dir); err != nil {
		release()
		return ctx, nil, err
	}
	return ctx, release, nil
}

func (m *Module) restore(ctx context.Context, owner, dir string) error {
	checkpoint, err := m.checkpoint(ctx, owner, dir)
	if err != nil || checkpoint == nil {
		return err
	}
	host, ok := m.d.Router().LookupRemote(owner)
	if !ok {
		return platforms.ErrRemoteOffline
	}
	maintenance, ok := host.(hostsvc.WorktreeMaintenance)
	if !ok {
		return fmt.Errorf("owner cannot restore cleaned worktree")
	}
	if err := maintenance.RestoreWorktree(ctx, *checkpoint); err != nil {
		return err
	}
	return m.forget(ctx, owner, checkpoint.Path)
}
