package git

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ocman/ocman/internal/gitexec"
	"github.com/ocman/ocman/internal/srvtiming"
)

// worktreeCommandTimeout bounds worktree probes and metadata operations.
const worktreeCommandTimeout = 15 * time.Second

// A full checkout can take much longer on large repositories or slow disks,
// including filters and post-checkout hooks after file progress reaches 100%.
// Removing one deletes as many files; killing it halfway leaves a partly
// deleted checkout that is still registered.
// Keep it bounded without applying the short metadata-command budget.
// A variable so tests need not wait for it.
var worktreeCheckoutTimeout = 2 * time.Minute

// worktreeCheckoutWorkers is how many processes write a new checkout's files.
// Git uses one by default. Writing thousands of small files mostly waits for the
// disk, so one is slow exactly when the machine is busy. Git still uses one for
// small checkouts and for files that need a filter, such as Git LFS.
const worktreeCheckoutWorkers = 4

// checkoutWorkersConfig returns the Git options for a parallel checkout, or none
// when the user configured the number of workers.
func checkoutWorkersConfig(ctx context.Context, repoRoot string) []string {
	if configured, err := optionalBaseOutput(ctx, repoRoot, "config", "--get", "checkout.workers"); err != nil || configured != "" {
		return nil
	}
	return []string{"-c", fmt.Sprintf("checkout.workers=%d", worktreeCheckoutWorkers)}
}

// addRetryMax is the number of times CreateWorktree will retry a `git worktree
// add` that fails due to a git index lock held by a concurrent git
// process. The back-off starts at addRetryDelay and doubles each
// attempt (capped at addRetryDelayMax).
const (
	addRetryMax      = 5
	addRetryDelay    = 50 * time.Millisecond
	addRetryDelayMax = 500 * time.Millisecond
)

// Worktree is one row from `git worktree list --porcelain`.
type Worktree struct {
	Path   string `json:"path"`
	Branch string `json:"branch"` // short name; empty for detached
	Head   string `json:"head"`
	Bare   bool   `json:"bare"`
	Locked bool   `json:"locked"`
	Main   bool   `json:"main"` // true for the primary worktree
}

// CreateWorktreeRequest captures the user's choice from the form.
type CreateWorktreeRequest struct {
	// RepoRoot is the absolute path of the main checkout.
	RepoRoot string
	// Branch is the (un-slugified) branch name. Required.
	Branch string
	// NewBranch is true when we should create a new branch off
	// BaseRef. False = check out an existing branch.
	NewBranch bool
	// BaseRef is the base when NewBranch is true. Ignored otherwise.
	BaseRef string
	// MustCreateBranch refuses existing branches instead of reusing them.
	MustCreateBranch bool
}

// CreateWorktreeResult tells the caller what happened.
type CreateWorktreeResult struct {
	Path   string `json:"path"`
	Branch string `json:"branch"`
	Reused bool   `json:"reused"` // true when the worktree already existed for the same branch
	// BranchExisted is true when the caller asked to create a new
	// branch (NewBranch=true) but a branch with that name already
	// existed locally, so we fell back to checking it out instead
	// of creating it. The caller (and ultimately the UI) should
	// warn the user that they're working on a pre-existing branch
	// rather than a freshly-cut one.
	BranchExisted bool `json:"branchExisted"`
}

// ListWorktrees runs `git worktree list --porcelain` and returns the parsed
// entries. The first entry is always the main checkout (Main=true).
func ListWorktrees(ctx context.Context, repoRoot string) ([]Worktree, error) {
	cctx, cancel := context.WithTimeout(ctx, worktreeCommandTimeout)
	defer cancel()
	cmd := gitexec.Command(cctx, "-C", repoRoot, "worktree", "list", "--porcelain")
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("git worktree list: %w", err)
	}
	return parseWorktreeList(string(out))
}

// parseWorktreeList parses the porcelain output of `git worktree list`.
// The format is line-oriented with blank-line-separated stanzas:
//
//	worktree <path>
//	HEAD <sha>
//	branch refs/heads/<short>          (or `bare` or `detached`)
//	locked                              (optional)
//
// We translate `refs/heads/foo` to the short form `foo`.
func parseWorktreeList(in string) ([]Worktree, error) {
	var entries []Worktree
	var cur Worktree
	var open bool
	flush := func() {
		if open {
			entries = append(entries, cur)
		}
		cur = Worktree{}
		open = false
	}

	for _, line := range strings.Split(in, "\n") {
		if line == "" {
			flush()
			continue
		}
		open = true
		switch {
		case strings.HasPrefix(line, "worktree "):
			cur.Path = strings.TrimPrefix(line, "worktree ")
		case strings.HasPrefix(line, "HEAD "):
			cur.Head = strings.TrimPrefix(line, "HEAD ")
		case strings.HasPrefix(line, "branch "):
			ref := strings.TrimPrefix(line, "branch ")
			cur.Branch = strings.TrimPrefix(ref, "refs/heads/")
		case line == "bare":
			cur.Bare = true
		case line == "detached":
			// Leave Branch empty.
		case line == "locked" || strings.HasPrefix(line, "locked "):
			cur.Locked = true
		}
	}
	flush()

	if len(entries) > 0 {
		entries[0].Main = true
	}
	return entries, nil
}

// CreateWorktree runs `git worktree add` with the right flags and handles
// idempotent reuse. The target path is computed via WorktreePathFor.
//
// Behaviour:
//   - If the target path already exists and `git worktree list`
//     reports a worktree there with the requested branch, return
//     Reused=true without invoking git.
//   - If the target path exists but is not the right worktree, return
//     ErrPathConflict.
//   - If the branch is already attached to another worktree, return
//     ErrBranchCheckedOutElsewhere.
func CreateWorktree(ctx context.Context, req CreateWorktreeRequest) (*CreateWorktreeResult, error) {
	if req.RepoRoot == "" || req.Branch == "" {
		return nil, fmt.Errorf("worktree: RepoRoot and Branch are required")
	}

	target := WorktreePathFor(req.RepoRoot, req.Branch)

	// Idempotency check: is there already a worktree at `target` for
	// the requested branch?
	existing, err := ListWorktrees(ctx, req.RepoRoot)
	if err != nil {
		return nil, err
	}
	for _, e := range existing {
		if filepath.Clean(e.Path) == filepath.Clean(target) {
			if e.Branch == req.Branch {
				if req.MustCreateBranch {
					return nil, fmt.Errorf("%w: %s", ErrBranchAlreadyExists, req.Branch)
				}
				return &CreateWorktreeResult{
					Path:   target,
					Branch: req.Branch,
					Reused: true,
				}, nil
			}
			return nil, fmt.Errorf("%w: %s -> %s", ErrPathConflict, target, e.Branch)
		}
		// If the user asked to attach an existing branch and that
		// branch is already in another worktree, fail fast — this
		// matches what git itself would do, but we surface the
		// typed error before the shell-out for cleaner UX.
		if !req.NewBranch && e.Branch == req.Branch {
			return nil, fmt.Errorf("%w: %s at %s",
				ErrBranchCheckedOutElsewhere, req.Branch, e.Path)
		}
	}

	// If `target` exists on disk but git doesn't know about it (a
	// stale dir from a previous `git worktree remove --force` or
	// manual rm), refuse rather than overwrite.
	if _, statErr := os.Stat(target); statErr == nil {
		return nil, fmt.Errorf("%w: %s exists but is not a tracked worktree",
			ErrPathConflict, target)
	}

	// Make sure the parent dir (.worktrees/<repo>) exists. git
	// worktree add creates the leaf, but not arbitrary intermediate
	// directories.
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return nil, fmt.Errorf("worktree: mkdir parent: %w", err)
	}

	// If the caller asked to create a new branch but one with that
	// name already exists locally, fall back to a plain checkout
	// rather than failing. The handler surfaces BranchExisted=true
	// so the UI can warn the user that they're working on a
	// pre-existing branch instead of a fresh one. The branch may
	// still be checked out elsewhere; the loop above already caught
	// that, and `git worktree add` will reject it below if some
	// other worktree picked it up between our ListWorktrees() and the add.
	newBranch := req.NewBranch
	branchExisted := false
	if newBranch && branchExists(ctx, req.RepoRoot, req.Branch) {
		if req.MustCreateBranch {
			return nil, fmt.Errorf("%w: %s", ErrBranchAlreadyExists, req.Branch)
		}
		newBranch = false
		branchExisted = true
	}

	args := append([]string{"-C", req.RepoRoot}, checkoutWorkersConfig(ctx, req.RepoRoot)...)
	args = append(args, "worktree", "add")
	if newBranch {
		basePhase := srvtiming.Begin(ctx, "worktree_base")
		base, err := freshWorktreeBase(ctx, req.RepoRoot, req.BaseRef)
		basePhase.End()
		if err != nil {
			return nil, err
		}
		if base == "" {
			return nil, fmt.Errorf("worktree: repository has no usable commit; use the current checkout or create an initial commit")
		}
		// Tracking the base would point push and pull at it, and writing that
		// to the shared config fails when several creations run at once.
		args = append(args, "--no-track", "-b", req.Branch, "--", target)
		args = append(args, base)
	} else {
		args = append(args, "--", target, req.Branch)
	}

	checkoutPhase := srvtiming.Begin(ctx, "worktree_checkout")
	defer checkoutPhase.End()
	delay := addRetryDelay
	var addErr error
	for attempt := 0; attempt <= addRetryMax; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(delay):
			}
			if delay*2 <= addRetryDelayMax {
				delay *= 2
			} else {
				delay = addRetryDelayMax
			}
		}

		cctx, cancel := context.WithTimeout(ctx, worktreeCheckoutTimeout)
		out, err := gitexec.Command(cctx, args...).CombinedOutput()
		cancel()
		if err == nil {
			return &CreateWorktreeResult{
				Path:          target,
				Branch:        req.Branch,
				Reused:        false,
				BranchExisted: branchExisted,
			}, nil
		}
		addErr = classifyAddError(err, string(out))
		if !errors.Is(addErr, ErrIndexLocked) {
			return nil, addErr
		}
	}
	return nil, addErr
}

// DeleteBranch removes a local branch after its newly-created worktree was rolled back.
func DeleteBranch(ctx context.Context, repoRoot, branch string) error {
	out, err := gitexec.Command(ctx, "-C", repoRoot, "branch", "-D", "--", branch).CombinedOutput()
	if err != nil {
		return fmt.Errorf("delete branch: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// CheckoutHead identifies what a checkout has checked out: its commit and branch
// ("HEAD" when detached).
func CheckoutHead(ctx context.Context, path string) (string, error) {
	out, err := gitexec.Command(ctx, "-C", path, "rev-parse", "HEAD", "--abbrev-ref", "HEAD").Output()
	if err != nil {
		return "", fmt.Errorf("reading checkout head: %w", err)
	}
	return strings.TrimSpace(string(out)), nil
}

// RenameBranch runs `git branch -m old new`; git also updates the HEAD of
// the worktree that has old checked out, so its path stays valid.
func RenameBranch(ctx context.Context, repoRoot, oldName, newName string) error {
	out, err := gitexec.Command(ctx, "-C", repoRoot, "branch", "-m", "--", oldName, newName).CombinedOutput()
	if err != nil {
		return fmt.Errorf("rename branch: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// RemoveWorktree runs `git worktree remove [--force] -- <path>` for a worktree in
// repoRoot. git itself enforces the important guards — it refuses the
// main checkout and refuses a dirty tree unless --force is given — so we
// just classify those two failures into typed errors:
//
//   - ErrMainWorktree when path is the primary worktree.
//   - ErrWorktreeDirty when path has uncommitted/untracked changes and
//     force is false (the caller can retry with force=true).
func RemoveWorktree(ctx context.Context, repoRoot, path string, force bool) error {
	if repoRoot == "" || path == "" {
		return fmt.Errorf("worktree: repoRoot and path are required")
	}
	args := []string{"-C", repoRoot, "worktree", "remove"}
	if force {
		args = append(args, "--force")
	}
	args = append(args, "--", path)

	cctx, cancel := context.WithTimeout(ctx, worktreeCheckoutTimeout)
	defer cancel()
	out, err := gitexec.Command(cctx, args...).CombinedOutput()
	if err == nil {
		return nil
	}
	return classifyRemoveError(err, string(out))
}

// classifyRemoveError maps a `git worktree remove` failure to a typed
// error when the message matches a known pattern.
func classifyRemoveError(err error, output string) error {
	out := strings.ToLower(output)
	switch {
	case strings.Contains(out, "is a main working tree"):
		return fmt.Errorf("%w: %s", ErrMainWorktree, strings.TrimSpace(output))
	case strings.Contains(out, "use --force to delete"),
		strings.Contains(out, "contains modified or untracked files"):
		return fmt.Errorf("%w: %s", ErrWorktreeDirty, strings.TrimSpace(output))
	default:
		return fmt.Errorf("git worktree remove: %w: %s", err, strings.TrimSpace(output))
	}
}

// branchExists reports whether a local branch named `branch` exists
// in repoRoot. Errors (including the branch genuinely not existing)
// are coerced to false — callers treat "unknown" the same as "no" and
// let `git worktree add` produce the authoritative error if any.
func branchExists(ctx context.Context, repoRoot, branch string) bool {
	cctx, cancel := context.WithTimeout(ctx, worktreeCommandTimeout)
	defer cancel()
	return gitexec.Command(cctx, "-C", repoRoot,
		"show-ref", "--verify", "--quiet", "refs/heads/"+branch).Run() == nil
}

// classifyAddError translates a `git worktree add` failure into one of
// our typed errors when the message matches a known pattern. Falls
// back to a wrapped error preserving git's own output.
func classifyAddError(err error, output string) error {
	out := strings.ToLower(output)
	switch {
	case strings.Contains(out, "is already used by worktree"),
		strings.Contains(out, "already checked out"):
		return fmt.Errorf("%w: %s", ErrBranchCheckedOutElsewhere, strings.TrimSpace(output))
	case strings.Contains(out, "already exists"):
		return fmt.Errorf("%w: %s", ErrPathConflict, strings.TrimSpace(output))
	case strings.Contains(out, "index.lock"),
		strings.Contains(out, "index file open failed"):
		return fmt.Errorf("%w: %s", ErrIndexLocked, strings.TrimSpace(output))
	default:
		return fmt.Errorf("git worktree add: %w: %s", err, strings.TrimSpace(output))
	}
}

// BaseRefBranch removes exactly one namespace from a resolved base ref.
func BaseRefBranch(ref string) string {
	if branch, ok := strings.CutPrefix(ref, "refs/heads/"); ok {
		return branch
	}
	return strings.TrimPrefix(ref, "refs/remotes/origin/")
}
