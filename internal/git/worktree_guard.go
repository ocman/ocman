package git

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/ocman/ocman/internal/gitexec"
)

// Guards name why a checkout must not be removed. Agents see these values.
const (
	GuardNotWorktree     = "not_a_worktree"
	GuardMainCheckout    = "main_checkout"
	GuardUnmanaged       = "unmanaged"
	GuardMissing         = "missing"
	GuardLocked          = "locked"
	GuardDirty           = "dirty"
	GuardIgnoredFiles    = "ignored_files"
	GuardSubmodules      = "submodules"
	GuardGitOperation    = "git_operation"
	GuardDetachedCommits = "detached_commits"
	GuardCallerCheckout  = "caller_checkout"
	GuardSessionBusy     = "session_busy"
	GuardSessionWaiting  = "session_waiting"
	GuardSessionQueued   = "session_queued"
	GuardSessionExternal = "session_external"
	GuardTerminal        = "terminal"
	GuardUnverified      = "unverified"
)

// WorktreeRefusal is a guard's decision to keep a checkout, not a failure.
type WorktreeRefusal struct {
	Guard  string `json:"guard"`
	Reason string `json:"reason"`
	// SessionID is the session that triggered a session guard.
	SessionID string `json:"session_id,omitempty"`
	cause     error
}

func (r *WorktreeRefusal) Error() string { return r.Reason }
func (r *WorktreeRefusal) Unwrap() error { return r.cause }

func refuseWorktree(guard, reason string) error {
	return &WorktreeRefusal{Guard: guard, Reason: reason}
}

// CheckRemovableWorktree admits a managed linked checkout of project whose
// removal loses nothing, and returns it. Unlike CheckCleanupWorktree it accepts
// a detached HEAD whose commit some branch contains.
func CheckRemovableWorktree(ctx context.Context, project, path string) (Worktree, error) {
	entries, err := ListWorktrees(ctx, project)
	if err != nil {
		return Worktree{}, err
	}
	var target *Worktree
	for i := range entries {
		if filepath.Clean(entries[i].Path) == path {
			target = &entries[i]
			break
		}
	}
	switch {
	case target == nil:
		return Worktree{}, refuseWorktree(GuardNotWorktree, "path is not a registered worktree of this project")
	case target.Main || target.Bare:
		return Worktree{}, refuseWorktree(GuardMainCheckout, "path is the project's main checkout")
	case target.Locked:
		return Worktree{}, refuseWorktree(GuardLocked, "worktree is locked")
	}
	if err := managedCleanupPath(project, path); err != nil {
		return Worktree{}, &WorktreeRefusal{Guard: GuardUnmanaged, Reason: "worktree is not managed by ocman: " + err.Error(), cause: err}
	}
	if info, err := os.Lstat(path); err != nil || !info.IsDir() {
		return Worktree{}, refuseWorktree(GuardMissing, "worktree directory is missing or symlinked")
	}
	if err := checkDisposableCheckout(ctx, path); err != nil {
		return Worktree{}, err
	}
	// Those checks take a while. A commit made meanwhile leaves the files clean.
	head, err := gitexec.Command(ctx, "-C", path, "rev-parse", "--verify", "HEAD").Output()
	if err != nil {
		return Worktree{}, fmt.Errorf("reading checkout head: %w", err)
	}
	if strings.TrimSpace(string(head)) != target.Head {
		return Worktree{}, refuseWorktree(GuardGitOperation, "HEAD moved while the worktree was being checked")
	}
	if target.Branch == "" {
		if err := checkHeadOnBranch(ctx, project, target.Head); err != nil {
			return Worktree{}, err
		}
	}
	return *target, nil
}

func checkHeadOnBranch(ctx context.Context, project, head string) error {
	ctx, cancel := context.WithTimeout(ctx, worktreeCommandTimeout)
	defer cancel()
	// Only stdout counts: a warning about a corrupt ref is not a branch.
	refs, err := gitexec.Command(ctx, "-C", project, "for-each-ref", "--count=1", "--format=%(refname)", "--contains", head, "refs/heads", "refs/remotes").Output()
	if err != nil {
		return fmt.Errorf("finding branches that contain HEAD: %w", err)
	}
	if len(strings.TrimSpace(string(refs))) == 0 {
		return refuseWorktree(GuardDetachedCommits, "HEAD is detached at commits that no branch contains")
	}
	return nil
}

// ManagedWorktree reports whether path is in the layout ocman creates for project.
func ManagedWorktree(project, path string) bool {
	return managedCleanupPath(project, path) == nil
}

// Local file states of a checkout. StateUnknown means it could not be read.
const (
	StateClean        = "clean"
	StateDirty        = GuardDirty
	StateIgnoredFiles = GuardIgnoredFiles
	StateUnknown      = "unknown"
)

// checkoutStateBudget bounds one listing however many checkouts it covers.
const (
	checkoutStateBudget  = 10 * time.Second
	checkoutStateWorkers = 4
)

// CheckoutStates reads the local file state of each checkout, in order.
// Checkouts not read within the budget are StateUnknown.
func CheckoutStates(ctx context.Context, entries []Worktree) []string {
	ctx, cancel := context.WithTimeout(ctx, checkoutStateBudget)
	defer cancel()
	states := make([]string, len(entries))
	next := make(chan int)
	var workers sync.WaitGroup
	for range min(checkoutStateWorkers, len(entries)) {
		workers.Go(func() {
			for i := range next {
				states[i] = checkoutState(ctx, entries[i])
			}
		})
	}
	for i := range entries {
		next <- i
	}
	close(next)
	workers.Wait()
	return states
}

func checkoutState(ctx context.Context, entry Worktree) string {
	if entry.Bare || ctx.Err() != nil {
		return StateUnknown
	}
	guard, _, err := localWork(ctx, entry.Path)
	switch {
	case err != nil:
		return StateUnknown
	case guard == "":
		return StateClean
	}
	return guard
}
