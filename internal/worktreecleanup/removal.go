package worktreecleanup

import (
	"context"
	"errors"
	"path/filepath"
	"slices"

	log "github.com/sirupsen/logrus"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/git"
	"github.com/ocman/ocman/internal/hostsvc"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/state"
)

// AdmitRemoval is AdmitCleanup for a checkout someone asked to remove. The
// archive and seven-day rules do not apply, but every session using the checkout
// must be idle. The returned lease fences off new work until it is released.
func (m *Module) AdmitRemoval(ctx context.Context, req hostsvc.WorktreeRemovalRequest) (context.Context, func(), error) {
	if m.d.Store == nil {
		return ctx, nil, platforms.ErrUnsupported
	}
	if usesCheckout(req.Path, req.CallerDirectory) {
		return ctx, nil, &git.WorktreeRefusal{Guard: git.GuardCallerCheckout, Reason: "the calling session works in this worktree"}
	}
	users, err := m.usersOf(ctx, state.LocalRemoteID, req.Path, usesCheckout)
	if err != nil {
		return ctx, nil, unverified(err, state.LocalRemoteID, req.Path, "could not verify the sessions using this worktree")
	}
	known := sessionIDs(users)
	ctx, release, err := m.d.Store.TryWorktreeMaintenance(ctx, state.DirectoryScope(state.LocalRemoteID, req.Path, known...))
	if err != nil {
		return ctx, nil, unverified(err, state.LocalRemoteID, req.Path, "other session work did not settle in time")
	}
	if err := m.verifyIdle(ctx, req.Path, known); err != nil {
		release()
		return ctx, nil, unverified(err, state.LocalRemoteID, req.Path, "could not verify the sessions using this worktree")
	}
	return ctx, release, nil
}

// unverified turns a failed check into a refusal, keeping one a guard decided.
func unverified(err error, owner, path, reason string) error {
	var refusal *git.WorktreeRefusal
	if errors.As(err, &refusal) {
		return err
	}
	removalLog(owner, path).WithError(err).Warn("worktree removal: " + reason)
	return &git.WorktreeRefusal{Guard: git.GuardUnverified, Reason: reason}
}

func removalLog(owner, path string) *log.Entry {
	return log.WithFields(log.Fields{"component": "worktreecleanup", "remote_id": owner, "worktree_path": path})
}

// usersOf lists the owner's sessions that use the checkout.
func (m *Module) usersOf(ctx context.Context, owner, path string, uses func(root, dir string) bool) ([]session, error) {
	owners, failed := m.inventoryOf(ctx, owner)
	if len(failed) != 0 {
		return nil, errors.New("owner inventory is incomplete")
	}
	return slices.DeleteFunc(owners[owner], func(s session) bool { return !uses(path, s.Directory) }), nil
}

// refuseNewUsers keeps the lease honest: it holds back work only on the sessions
// that were known when it was taken.
func refuseNewUsers(users []session, known []string) error {
	for _, s := range users {
		if !slices.Contains(known, s.ID) {
			return refuseSession(s.ID, git.GuardUnverified, "a session started using this worktree during the checks")
		}
	}
	return nil
}

func (m *Module) verifyIdle(ctx context.Context, path string, known []string) error {
	users, err := m.usersOf(ctx, state.LocalRemoteID, path, usesCheckout)
	if err != nil {
		return err
	}
	if err := refuseNewUsers(users, known); err != nil {
		return err
	}
	idle := map[state.Key]int64{}
	for _, s := range users {
		if err := refuseUnsettled(s.Session); err != nil {
			return err
		}
		if err := m.verifySessionWork(ctx, s); err != nil {
			return err
		}
		if !within(path, s.Directory) {
			// Receipts are found by path, so its next message could not restore it.
			return refuseSession(s.ID, git.GuardUnverified, "session reaches this worktree through a symlink and could not get it back")
		}
		idle[state.Key{Platform: s.route, SessionID: s.ID}] = activityStamp(s.Session)
	}
	if err := m.verifyRuntimeInventory(ctx, path, idle, usesCheckout); err != nil {
		return err
	}
	return m.refuseOpenCheckout(ctx, path)
}

// refuseUnsettled names the guard for each way settled can be false.
func refuseUnsettled(s db.Session) error {
	switch {
	case needsUser(s):
		return refuseSession(s.ID, git.GuardSessionWaiting, "session is waiting on the user")
	case s.Status == db.StatusBusy:
		return refuseSession(s.ID, git.GuardSessionBusy, "session is busy")
	case s.BackgroundTaskCount != 0 || s.BackgroundServiceCount != 0:
		return refuseSession(s.ID, git.GuardSessionBusy, "session has background work")
	case !settled(s):
		return refuseSession(s.ID, git.GuardUnverified, "session status is unknown or outdated")
	}
	return nil
}

func needsUser(s db.Session) bool {
	return s.Status == db.StatusWaiting || s.PendingPermission || s.PendingQuestion
}

// usesCheckout is within for paths on this machine. Git reports real paths,
// while a session may have been started through a symlink to its checkout.
func usesCheckout(root, dir string) bool {
	if within(root, dir) {
		return true
	}
	if dir == "" {
		return false
	}
	resolved, err := filepath.EvalSymlinks(dir)
	return err == nil && within(root, resolved)
}

// RecordRemoval runs remove with a receipt in place, so the next message to an
// idle session recreates its checkout from the retained branch. A detached
// checkout has no branch to come back to and gets no receipt.
func (m *Module) RecordRemoval(ctx context.Context, checkpoint hostsvc.WorktreeCheckpoint, remove func() error) error {
	// The checkout exists, so an earlier removal's receipt is obsolete.
	if err := m.forget(ctx, state.LocalRemoteID, checkpoint.Path); err != nil {
		return err
	}
	if checkpoint.Branch == "" {
		return remove()
	}
	if err := m.remember(ctx, state.LocalRemoteID, checkpoint); err != nil {
		return err
	}
	removeErr := remove()
	reason := ""
	if removeErr != nil {
		reason = removeErr.Error()
	}
	if err := m.outcome(context.WithoutCancel(ctx), state.LocalRemoteID, checkpoint.Path, reason, removeErr == nil); err != nil {
		// The receipt itself is durable; only its outcome is missing.
		removalLog(state.LocalRemoteID, checkpoint.Path).WithError(err).Warn("worktree removal: recording the outcome failed")
	}
	return removeErr
}
