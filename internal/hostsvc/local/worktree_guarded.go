package local

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/ocman/ocman/internal/git"
	"github.com/ocman/ocman/internal/hostsvc"
	"github.com/ocman/ocman/internal/platforms"
)

// guardedCheckTimeout bounds waiting for other sessions' admitted work and
// checking the guards, before anything is deleted.
const guardedCheckTimeout = 30 * time.Second

func (h *Host) InspectWorktrees(ctx context.Context, dir string) ([]hostsvc.WorktreeDetail, error) {
	project, err := git.ResolveMainRepoRoot(ctx, dir)
	if err != nil {
		return nil, err
	}
	entries, err := git.ListWorktrees(ctx, project)
	if err != nil {
		return nil, err
	}
	states := git.CheckoutStates(ctx, entries)
	out := make([]hostsvc.WorktreeDetail, len(entries))
	for i, entry := range entries {
		out[i] = hostsvc.WorktreeDetail{Worktree: entry, State: states[i], Managed: !entry.Main && git.ManagedWorktree(project, entry.Path)}
	}
	return out, nil
}

func (h *Host) RemoveGuardedWorktree(ctx context.Context, req hostsvc.WorktreeRemovalRequest) (*hostsvc.WorktreeRemoval, error) {
	if h.deps.AdmitWorktreeRemoval == nil || h.deps.RecordWorktreeRemoval == nil {
		return nil, platforms.ErrUnsupported
	}
	removed, err := h.removeGuarded(ctx, req)
	var refusal *git.WorktreeRefusal
	if errors.As(err, &refusal) {
		return &hostsvc.WorktreeRemoval{Refusal: refusal}, nil
	}
	if err != nil {
		return nil, err
	}
	return &hostsvc.WorktreeRemoval{Removed: true, Branch: removed.Branch, Head: removed.Head}, nil
}

func (h *Host) removeGuarded(ctx context.Context, req hostsvc.WorktreeRemovalRequest) (git.Worktree, error) {
	checkCtx, cancel := context.WithTimeout(ctx, guardedCheckTimeout)
	defer cancel()
	project, err := git.ResolveMainRepoRoot(checkCtx, req.Dir)
	if err != nil {
		return git.Worktree{}, err
	}
	// Most refusals need no lease, which all other session work waits on.
	if _, err := git.CheckRemovableWorktree(checkCtx, project, req.Path); err != nil {
		return git.Worktree{}, err
	}
	checkCtx, release, err := h.deps.AdmitWorktreeRemoval(checkCtx, req)
	if err != nil {
		return git.Worktree{}, err
	}
	defer release()
	if err := h.checkWorktreeTerminals(checkCtx, req.Path); err != nil {
		return git.Worktree{}, &git.WorktreeRefusal{Guard: git.GuardTerminal, Reason: err.Error()}
	}
	target, err := git.CheckRemovableWorktree(checkCtx, project, req.Path)
	if err != nil {
		return git.Worktree{}, err
	}
	if err := checkCtx.Err(); err != nil {
		return git.Worktree{}, err
	}
	checkpoint := hostsvc.WorktreeCheckpoint{Project: project, Path: req.Path, Branch: target.Branch, Head: target.Head}
	// A caller that goes away must not leave a half-deleted checkout behind.
	removeCtx, cancelRemove := context.WithTimeout(context.WithoutCancel(checkCtx), cleanupRemovalTimeout)
	defer cancelRemove()
	err = h.deps.RecordWorktreeRemoval(removeCtx, checkpoint, func() error {
		return git.RemoveWorktree(removeCtx, project, req.Path, false)
	})
	switch {
	case errors.Is(err, git.ErrWorktreeDirty):
		return git.Worktree{}, &git.WorktreeRefusal{Guard: git.GuardDirty, Reason: err.Error()}
	case errors.Is(err, context.DeadlineExceeded):
		return git.Worktree{}, fmt.Errorf("removal took longer than %s and was stopped; the checkout may be partly deleted, but its commits are safe: %w", cleanupRemovalTimeout, err)
	}
	return target, err
}
