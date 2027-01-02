package hostsvc

import (
	"context"

	"github.com/ocman/ocman/internal/git"
)

// WorktreeCheckpoint preserves enough identity to recover the exact checkout.
type WorktreeCheckpoint struct {
	Project string `json:"project"`
	Path    string `json:"path"`
	Branch  string `json:"branch"`
	Head    string `json:"head"`
}

type WorktreeSessionCheck struct {
	Platform    string `json:"platform"`
	SessionID   string `json:"sessionId"`
	TimeUpdated int64  `json:"timeUpdated"`
}

type CleanupWorktreeRequest struct {
	WorktreeCheckpoint
	Sessions []WorktreeSessionCheck `json:"sessions"`
}

// WorktreeMaintenance is deliberately separate from force-capable manual
// removal. Older owners answer unsupported instead of ignoring safety options.
type WorktreeMaintenance interface {
	CleanupWorktree(context.Context, CleanupWorktreeRequest) error
	RestoreWorktree(context.Context, WorktreeCheckpoint) error
}

// WorktreePreflight runs the owner's file and terminal checks for a removal without
// admitting one. CleanupWorktree repeats them, so passing allows nothing. Optional:
// without it, only an attempted removal finds out.
type WorktreePreflight interface {
	PreflightCleanup(context.Context, WorktreeCheckpoint) error
}

// WorktreeDetail is a checkout with what decides whether it can be removed.
type WorktreeDetail struct {
	git.Worktree
	// State is one of git's checkout states: clean, dirty or unknown.
	State string `json:"state"`
	// Managed means ocman's worktree layout, the only one it removes.
	Managed bool `json:"managed"`
}

type WorktreeRemovalRequest struct {
	// Dir is any directory in the project. Path is the checkout to remove.
	Dir  string `json:"dir"`
	Path string `json:"path"`
	// CallerDirectory is the calling session's checkout when it runs on the owner.
	CallerDirectory string `json:"callerDirectory,omitempty"`
}

// WorktreeRemoval reports a removed checkout, or the guard that kept it.
type WorktreeRemoval struct {
	Removed bool                 `json:"removed"`
	Branch  string               `json:"branch,omitempty"`
	Head    string               `json:"head,omitempty"`
	Refusal *git.WorktreeRefusal `json:"refusal,omitempty"`
}

// GuardedWorktrees removes a checkout only after the owner has checked every
// guard itself. It has no force option, and owners that predate it answer
// ErrUnsupported; callers must never fall back to Host.RemoveWorktree.
type GuardedWorktrees interface {
	InspectWorktrees(ctx context.Context, dir string) ([]WorktreeDetail, error)
	RemoveGuardedWorktree(context.Context, WorktreeRemovalRequest) (*WorktreeRemoval, error)
}
