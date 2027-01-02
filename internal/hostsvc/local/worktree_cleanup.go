package local

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/ocman/ocman/internal/git"
	"github.com/ocman/ocman/internal/hostsvc"
)

func (h *Host) beginWorktreeActivity(ctx context.Context, dir string) (context.Context, func(), error) {
	if h.deps.WorktreeActivity == nil {
		return ctx, func() {}, nil
	}
	return h.deps.WorktreeActivity(ctx, dir)
}

// cleanupRemovalTimeout is shorter than the limit on a removal someone asked
// for: automatic cleanup holds a lease that work on the checkout's sessions waits on.
// A variable so tests need not wait for it.
var cleanupRemovalTimeout = 15 * time.Second

func (h *Host) CleanupWorktree(ctx context.Context, req hostsvc.CleanupWorktreeRequest) error {
	if h.deps.AdmitWorktreeCleanup == nil {
		return fmt.Errorf("automatic cleanup is unavailable")
	}
	ctx, release, err := h.deps.AdmitWorktreeCleanup(ctx, req)
	if err != nil {
		return err
	}
	defer release()
	if err := h.PreflightCleanup(ctx, req.WorktreeCheckpoint); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, cleanupRemovalTimeout)
	defer cancel()
	return git.RemoveWorktree(ctx, req.Project, req.Path, false)
}

var _ hostsvc.WorktreePreflight = (*Host)(nil)

// PreflightCleanup runs the checks that need no admission. CleanupWorktree runs them
// again under the lease.
func (h *Host) PreflightCleanup(ctx context.Context, checkpoint hostsvc.WorktreeCheckpoint) error {
	if err := h.checkWorktreeTerminals(ctx, checkpoint.Path); err != nil {
		return err
	}
	return git.CheckCleanupWorktree(ctx, checkpoint.Project, checkpoint.Path, checkpoint.Branch, checkpoint.Head)
}

// checkWorktreeTerminals checks both managed terminals and all tmux sessions on
// the owner. Any inspection error keeps the checkout, including an unavailable
// tmux server.
func (h *Host) checkWorktreeTerminals(ctx context.Context, worktree string) error {
	if h.deps.CheckWorktreeTerminals != nil {
		if err := h.deps.CheckWorktreeTerminals(ctx, worktree); err != nil {
			return err
		}
	}
	windows, err := h.TermWindows(ctx, worktree)
	if err != nil {
		return err
	}
	if len(windows) != 0 {
		return fmt.Errorf("worktree has terminal windows")
	}
	sessions, err := h.TmuxSessions(ctx)
	if err != nil {
		return err
	}
	for _, session := range sessions {
		path := filepath.Clean(session.Path)
		if path == worktree || strings.HasPrefix(path, worktree+string(filepath.Separator)) {
			return fmt.Errorf("worktree has a tmux session")
		}
	}
	return nil
}

// rollbackTimeout bounds how long a failed launch waits for other sessions'
// admitted work before it leaves its checkout in place.
const rollbackTimeout = 10 * time.Second

// checkoutHeadTimeout bounds reading what a new checkout started from.
const checkoutHeadTimeout = 5 * time.Second

// rollbackWorktree removes the checkout a failed launch created, and the branch
// if deleteBranch is set. A checkout is visible to terminals and other sessions
// before its launch settles, so one that is in use, has local changes or has
// moved from head is kept.
func (h *Host) rollbackWorktree(ctx context.Context, repoRoot string, created *git.CreateWorktreeResult, head string, deleteBranch bool) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), rollbackTimeout)
	defer cancel()
	if h.deps.AdmitWorktreeRollback != nil {
		admitted, release, err := h.deps.AdmitWorktreeRollback(ctx, created.Path)
		if err != nil {
			return err
		}
		defer release()
		ctx = admitted
	}
	if err := h.checkWorktreeTerminals(ctx, created.Path); err != nil {
		return err
	}
	if now, err := git.CheckoutHead(ctx, created.Path); err != nil {
		return err
	} else if head == "" || now != head {
		return fmt.Errorf("worktree moved to another branch or commit")
	}
	if err := git.RemoveWorktree(ctx, repoRoot, created.Path, false); err != nil {
		return err
	}
	if !deleteBranch {
		return nil
	}
	return git.DeleteBranch(ctx, repoRoot, created.Branch)
}

func (h *Host) RestoreWorktree(ctx context.Context, checkpoint hostsvc.WorktreeCheckpoint) error {
	if h.deps.WorktreeLease != nil {
		leaseCtx, release := h.deps.WorktreeLease(ctx, checkpoint.Path)
		defer release()
		ctx = leaseCtx
	}
	return git.RestoreCleanupWorktree(ctx, checkpoint.Project, checkpoint.Path, checkpoint.Branch, checkpoint.Head)
}
