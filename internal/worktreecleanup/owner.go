package worktreecleanup

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/git"
	"github.com/ocman/ocman/internal/hostsvc"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/state"
)

// AdmitCleanup repeats the inventory and activity checks on the filesystem
// owner, holding its mutation fence through the host's final Git checks/remove.
func (m *Module) AdmitCleanup(ctx context.Context, req hostsvc.CleanupWorktreeRequest) (context.Context, func(), error) {
	if m.d.Store == nil {
		return ctx, nil, fmt.Errorf("cleanup requires durable state")
	}
	sessions := make([]string, len(req.Sessions))
	for i, s := range req.Sessions {
		sessions[i] = s.SessionID
	}
	// A hub's request arrives without the lease, so list the sessions before it.
	native, err := m.d.Native.read(ctx, m.d.Entries(), m.now(), 2*nativeRefresh)
	if err != nil {
		return ctx, nil, err
	}
	ctx, release := m.d.Store.WorktreeMaintenance(ctx, state.DirectoryScope(state.LocalRemoteID, req.Path, sessions...))
	if err := m.verifyOwner(ctx, req, native); err != nil {
		release()
		return ctx, nil, err
	}
	if err := m.remember(ctx, state.LocalRemoteID, req.WorktreeCheckpoint); err != nil {
		release()
		return ctx, nil, err
	}
	return ctx, release, nil
}

// AdmitRollback fences off new sessions and terminals while the host removes the
// checkout of a failed launch, and refuses when any session already uses it.
func (m *Module) AdmitRollback(ctx context.Context, path string) (context.Context, func(), error) {
	if m.d.Store == nil {
		return ctx, func() {}, nil
	}
	ctx, release, err := m.d.Store.TryWorktreeMaintenance(ctx, state.DirectoryScope(state.LocalRemoteID, path))
	if err != nil {
		return ctx, nil, fmt.Errorf("waiting for other work to settle: %w", err)
	}
	if err := m.verifyRuntimeInventory(ctx, path, nil, within); err != nil {
		release()
		return ctx, nil, err
	}
	return ctx, release, nil
}

func (m *Module) verifyOwner(ctx context.Context, req hostsvc.CleanupWorktreeRequest, native []nativeSession) error {
	directoryAt, err := m.directoryActivity(ctx, state.LocalRemoteID, req.Path)
	if err != nil {
		return err
	}
	if directoryAt+retention.Milliseconds() > m.now().UnixMilli() {
		return fmt.Errorf("recent owner-local directory activity")
	}
	if m.d.Idle != nil {
		if err := m.d.Idle(ctx); err != nil {
			return err
		}
	}
	if len(req.Sessions) == 0 {
		return fmt.Errorf("missing session safety snapshot")
	}
	expected := map[state.Key]int64{}
	for _, s := range req.Sessions {
		expected[state.Key{Platform: s.Platform, SessionID: s.SessionID}] = s.TimeUpdated
	}
	owners, failed := m.inventoryOf(ctx, state.LocalRemoteID, func(dir string) bool { return within(req.Path, dir) })
	if len(failed[state.LocalRemoteID]) != 0 {
		return fmt.Errorf("owner inventory is incomplete")
	}
	seen := 0
	for _, s := range owners[state.LocalRemoteID] {
		updated, ok := expected[state.Key{Platform: s.route, SessionID: s.ID}]
		if !ok || updated != activityStamp(s.Session) || !finished(s.Session) {
			return fmt.Errorf("session inventory changed or work is active")
		}
		seen++
		var at int64
		if err := m.d.Store.ReadOnlySQL().QueryRowContext(ctx, `SELECT COALESCE(MAX(activity_at), 0) FROM worktree_cleanup_activity WHERE platform = ? AND session_id = ?`, s.key.Platform, s.ID).Scan(&at); err != nil {
			return err
		}
		if at+retention.Milliseconds() > m.now().UnixMilli() {
			return fmt.Errorf("recent owner-local session activity")
		}
		queued, err := m.hasQueuedWork(ctx, s)
		if err != nil {
			return err
		}
		if queued {
			return refuseSession(s.ID, git.GuardSessionQueued, "session has queued work")
		}
	}
	if seen != len(expected) {
		return fmt.Errorf("owning sessions disappeared")
	}
	if err := refuseUnknownSessions(native, req.Path, expected); err != nil {
		return err
	}
	return m.refuseOpenCheckout(ctx, req.Path)
}

// refuseOpenCheckout keeps a checkout that an agent has open in a program Ocman
// did not start. Such a session can be one Ocman knows and considers finished.
func (m *Module) refuseOpenCheckout(ctx context.Context, path string) error {
	for _, entry := range m.d.Entries() {
		reader, ok := entry.Platform.(platforms.OpenCheckoutReader)
		if remote, _ := platforms.SplitPlatformID(string(entry.Key)); remote != "" || !ok {
			continue
		}
		dirs, err := reader.OpenCheckouts(ctx)
		if err != nil {
			return err
		}
		if slices.ContainsFunc(dirs, func(dir string) bool { return usesCheckout(path, dir) }) {
			return &git.WorktreeRefusal{Guard: git.GuardSessionBusy, Reason: "a session is open in this checkout"}
		}
	}
	return nil
}

// refuseUnknownSessions catches what ocman's database does not hold: a session
// it has not imported yet, or an extra workspace of an Antigravity conversation.
// The database stays the authority, so a platform that is gone or cannot answer
// does not keep the checkout.
func refuseUnknownSessions(native []nativeSession, path string, expected map[state.Key]int64) error {
	for _, s := range native {
		if _, ok := expected[s.key]; !ok && within(path, s.directory) {
			return refuseSession(s.key.SessionID, git.GuardUnverified, "a session missing from ocman's inventory uses this checkout")
		}
	}
	return nil
}

// verifySessionWork asks the owning adapter itself, because the stored inventory
// can lag behind a turn, a queue or background work that just started. A removed
// platform has nobody left to ask and runs nothing.
func (m *Module) verifySessionWork(ctx context.Context, s session) error {
	queued, err := m.hasQueuedWork(ctx, s)
	if err != nil {
		return err
	}
	if queued {
		return refuseSession(s.ID, git.GuardSessionQueued, "session has queued work")
	}
	p := m.adapter(s.route)
	if p == nil && m.d.Stored != nil {
		return nil
	}
	if p == nil {
		return fmt.Errorf("session %s: adapter disappeared", s.ID)
	}
	reader, ok := p.(platforms.LifecycleReader)
	if !ok {
		return fmt.Errorf("session %s: owner cannot verify its lifecycle", s.ID)
	}
	life, err := reader.SessionLifecycle(ctx, s.ID)
	if err != nil {
		return fmt.Errorf("session %s: %w", s.ID, err)
	}
	switch {
	case life == nil:
		return refuseSession(s.ID, git.GuardUnverified, "session lifecycle is unknown")
	case life.ReadOnly || life.External:
		return refuseSession(s.ID, git.GuardSessionExternal, "session is externally managed")
	case life.Status == db.StatusWaiting:
		return refuseSession(s.ID, git.GuardSessionWaiting, "session is waiting on the user")
	case life.Status != s.Status:
		return refuseSession(s.ID, git.GuardSessionBusy, "session is active or its lifecycle changed")
	}
	live := p.LiveStatus(s.ID)
	if live != nil && (live.PendingPermission || live.PendingQuestion) {
		return refuseSession(s.ID, git.GuardSessionWaiting, "session is waiting on the user")
	}
	if live != nil && (live.Status == "busy" || live.BackgroundTaskCount != 0 || live.BackgroundServiceCount != 0) {
		return refuseSession(s.ID, git.GuardSessionBusy, "session has live work")
	}
	if background, ok := p.(platforms.BackgroundTaskManager); ok {
		snapshot, err := background.BackgroundTasks(ctx, s.ID)
		if err != nil && !errors.Is(err, platforms.ErrUnsupported) {
			return err
		}
		if snapshot != nil && snapshot.Count != 0 {
			return refuseSession(s.ID, git.GuardSessionBusy, "session has background work")
		}
	}
	if queue, ok := p.(platforms.NativeQueue); ok {
		held, err := queue.NativeQueued(ctx, s.ID)
		if err != nil && !errors.Is(err, platforms.ErrUnsupported) {
			return err
		}
		if len(held) != 0 {
			return refuseSession(s.ID, git.GuardSessionQueued, "session has native queued work")
		}
	}
	return nil
}

func refuseSession(id, guard, reason string) error {
	return &git.WorktreeRefusal{Guard: guard, Reason: reason, SessionID: id}
}

func (m *Module) verifyRuntimeInventory(ctx context.Context, path string, expected map[state.Key]int64, uses func(root, dir string) bool) error {
	for _, entry := range m.d.Entries() {
		if remote, _ := platforms.SplitPlatformID(string(entry.Key)); remote != "" {
			continue
		}
		reader, ok := entry.Platform.(platforms.RuntimeSessionReader)
		if !ok {
			return fmt.Errorf("owner cannot verify native session inventory")
		}
		rows, err := reader.GetSessionIdentities(ctx)
		if err != nil {
			return err
		}
		for _, row := range rows {
			if !uses(path, row.Directory) {
				continue
			}
			updated, ok := expected[state.Key{Platform: string(entry.Key), SessionID: row.ID}]
			if !ok {
				return refuseSession(row.ID, git.GuardUnverified, "a session missing from ocman's inventory uses this checkout")
			}
			life, err := reader.GetSessionLifecycle(ctx, row.ID)
			if err != nil {
				return err
			}
			if life.Status == "waiting" {
				return refuseSession(row.ID, git.GuardSessionWaiting, "native session is waiting on the user")
			}
			if life.Directory != row.Directory || life.Status == "busy" || life.LatestMessageCreated > updated {
				return refuseSession(row.ID, git.GuardSessionBusy, "native session is active or moved")
			}
		}
	}
	return nil
}
