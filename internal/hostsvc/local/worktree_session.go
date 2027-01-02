package local

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"time"

	"github.com/google/uuid"
	log "github.com/sirupsen/logrus"

	"github.com/ocman/ocman/internal/git"
	"github.com/ocman/ocman/internal/hostsvc"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/platforms/opencode/provider"
	"github.com/ocman/ocman/internal/sessionsvc"
	"github.com/ocman/ocman/internal/srvtiming"
)

// provisionalPrefix names an automatic worktree until the small model has
// picked a descriptive name in the background.
const provisionalPrefix = "session-"

// CreateWorktreeSession runs on the owning host and uses the project's single
// managed OpenCode instance. Automatic names always create a fresh branch.
//
// Automatic names start provisional (session-<id8>) so the LLM naming call
// never sits on the first message's critical path; nameWorktree renames the
// branch and title afterwards while the worktree path stays put.
func (h *Host) CreateWorktreeSession(ctx context.Context, req hostsvc.WorktreeSessionRequest) (*hostsvc.WorktreeSessionResult, error) {
	outer := ctx
	// Admission restores a project directory that automatic cleanup removed, so
	// it comes before anything reads the project.
	admitPhase := srvtiming.Begin(outer, "worktree_admit")
	ctx, release, err := h.beginWorktreeActivity(outer, req.ProjectDir)
	admitPhase.End()
	if err != nil {
		return nil, err
	}
	defer release()
	if req.Platform == "" {
		if h.deps.DefaultPlatform != nil {
			var err error
			req.Platform, err = h.deps.DefaultPlatform(ctx)
			if err != nil {
				return nil, err
			}
		} else {
			req.Platform = string(platforms.OpenCodeID)
		}
	}
	repoRoot, err := git.ResolveRepoRoot(ctx, req.ProjectDir)
	if err != nil {
		return nil, err
	}
	if h.deps.PlatformEnabled != nil && !h.deps.PlatformEnabled(req.Platform) {
		return nil, fmt.Errorf("platform %q is disabled", req.Platform)
	}
	if req.Platform != string(platforms.OpenCodeID) && h.deps.Runtimes[req.Platform] == nil {
		return nil, fmt.Errorf("runtime for platform %q is unavailable", req.Platform)
	}
	suffix := ""
	if req.AutoName {
		suffix = uuid.NewString()[:8]
		req.Branch = provisionalPrefix + suffix
		req.NewBranch = true
		req.MustCreateBranch = true
	}

	// Check eligibility before launching a runtime, but leave default selection
	// to worktree creation so it can discover and fetch the remote default.
	if req.NewBranch && req.BaseRef == "" {
		base, err := git.ResolveBaseRef(ctx, repoRoot)
		if err != nil {
			return nil, err
		}
		if base == "" {
			return nil, fmt.Errorf("worktree: repository has no usable commit; use the current checkout or create an initial commit")
		}
	}

	// A failed attempt removes its checkout, so no other attempt may start
	// using that checkout until this one has settled. The rollback needs the
	// exclusive side of the activity lease, so give the lease up for this wait: a
	// waiting launch would otherwise block the one it waits for.
	release()
	leasePhase := srvtiming.Begin(outer, "worktree_lease")
	unlock, err := h.lockCheckout(outer, git.WorktreePathFor(repoRoot, req.Branch))
	if err != nil {
		leasePhase.End()
		return nil, err
	}
	defer unlock()
	ctx, release, err = h.beginWorktreeActivity(outer, req.ProjectDir)
	if err != nil {
		leasePhase.End()
		return nil, err
	}
	if h.deps.WorktreeLease != nil {
		// Git may reuse any checkout of the project, so keep all of them in place
		// until the session is recorded in the one it got.
		releaseProject := release
		leaseCtx, releaseCheckouts := h.deps.WorktreeLease(ctx, filepath.Dir(git.WorktreePathFor(repoRoot, req.Branch)))
		ctx, release = leaseCtx, func() { releaseCheckouts(); releaseProject() }
	}
	defer release()
	leasePhase.End()

	// The instance probe and the checkout are independent; overlap them.
	type ensureResult struct {
		res *hostsvc.EnsureRuntimeResult
		err error
	}
	ensuredCh := make(chan ensureResult, 1)
	hostsvc.ReportProgress(ctx, hostsvc.StepPlatform, hostsvc.StepActive)
	go func() {
		runtimePhase := srvtiming.Begin(ctx, "runtime_ready")
		res, err := h.EnsureRuntime(ctx, req.Platform, repoRoot)
		runtimePhase.End()
		hostsvc.FinishStep(ctx, hostsvc.StepPlatform, err)
		ensuredCh <- ensureResult{res, err}
	}()

	hostsvc.ReportProgress(ctx, hostsvc.StepWorktree, hostsvc.StepActive)
	res, err := git.CreateWorktree(ctx, git.CreateWorktreeRequest{
		RepoRoot: repoRoot, Branch: req.Branch, NewBranch: req.NewBranch,
		BaseRef: req.BaseRef, MustCreateBranch: req.MustCreateBranch,
	})
	hostsvc.FinishStep(ctx, hostsvc.StepWorktree, err)
	head := ""
	if err == nil && !res.Reused {
		// Read it before anyone else can move it, also for a caller that has just
		// given up. An unknown head keeps the checkout.
		headCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), checkoutHeadTimeout)
		head, _ = git.CheckoutHead(headCtx, res.Path)
		cancel()
	}
	ensured := <-ensuredCh
	if err != nil {
		return nil, err
	}
	rollback := func() {
		// Remove only what this attempt created: never a reused checkout, and
		// the branch only if it did not exist before.
		if res.Reused {
			return
		}
		release() // the rollback needs the exclusive side of this lease
		if err := h.rollbackWorktree(outer, repoRoot, res, head, req.NewBranch && !res.BranchExisted); err != nil {
			log.WithContext(ctx).WithError(err).WithField("worktree_path", res.Path).Warn("worktree: keeping the checkout of a failed launch")
		}
	}
	if ensured.err != nil {
		rollback()
		return nil, fmt.Errorf("ensuring project opencode: %w", ensured.err)
	}
	if !res.Reused && req.Platform == string(platforms.OpenCodeID) {
		seedOpencodeDeps(ctx, repoRoot, res.Path, req.Creation)
	}
	port := ensured.res.Port()
	if h.deps.CreateSession == nil && h.deps.CreatePlatformSession == nil {
		rollback()
		return nil, fmt.Errorf("CreateWorktreeSession: CreateSession dep not wired")
	}
	request := platforms.CreateSessionRequest{Directory: res.Path, Port: port, Title: req.Title, Creation: req.Creation}
	inherited := h.inheritWorktreeModel(ctx, req.Platform, req.InheritModel, &request)
	// Automatic sessions keep OpenCode's default title so OpenCode titles
	// them from the first message; the branch name is no title.
	if request.Title == "" && !req.AutoName {
		request.Title = req.Branch
	}
	var created *platforms.CreateSessionResponse
	hostsvc.ReportProgress(ctx, hostsvc.StepSession, hostsvc.StepActive)
	if h.deps.CreatePlatformSession != nil {
		created, err = h.deps.CreatePlatformSession(ctx, req.Platform, request, req.PermissionRules)
	} else if req.PermissionRules != nil {
		if h.deps.CreateConfiguredSession == nil {
			rollback()
			return nil, fmt.Errorf("CreateWorktreeSession: CreateConfiguredSession dep not wired")
		}
		created, err = h.deps.CreateConfiguredSession(ctx, request, req.PermissionRules)
	} else {
		created, err = h.deps.CreateSession(ctx, request)
	}
	hostsvc.FinishStep(ctx, hostsvc.StepSession, err)
	if err != nil {
		var cleanup *sessionsvc.ConfiguredSessionCleanupError
		var pending *platforms.CreationPendingError
		if !errors.As(err, &cleanup) && !errors.As(err, &pending) {
			rollback()
		}
		return nil, fmt.Errorf("creating worktree session: %w", err)
	}
	if name := h.worktreeNamer(req.Platform, port); req.AutoName && name != nil {
		// Naming is best-effort: once finalized the provisional branch stays.
		if bg, finish, ok := h.startDetached(ctx, 30*time.Second); ok {
			go func() {
				defer finish()
				h.nameWorktree(bg, name, created.ID, repoRoot, req.Branch, suffix, req.Prompt)
			}()
		}
	}
	return &hostsvc.WorktreeSessionResult{
		SessionID: created.ID, WorktreePath: res.Path, Branch: res.Branch,
		Reused: res.Reused, BranchExisted: res.BranchExisted,
		InheritedModelApplied: inherited,
	}, nil
}

// lockCheckout serializes session creation per checkout path. Waiting ends with
// the caller's context.
func (h *Host) lockCheckout(ctx context.Context, path string) (func(), error) {
	done := make(chan struct{})
	for {
		current, busy := h.checkouts.LoadOrStore(path, done)
		if !busy {
			return func() {
				h.checkouts.Delete(path)
				close(done)
			}, nil
		}
		select {
		case <-current.(chan struct{}):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

func (h *Host) inheritWorktreeModel(ctx context.Context, platform, candidate string, req *platforms.CreateSessionRequest) bool {
	if candidate == "" || h.deps.ModelAvailable == nil {
		return false
	}
	available, err := h.deps.ModelAvailable(ctx, platform, platforms.DirectoryCatalogRequest{Directory: req.Directory, Port: req.Port, ModelsOnly: true}, candidate)
	if err != nil || !available {
		return false
	}
	var creation platforms.CreationIdentity
	if req.Creation != nil {
		creation = *req.Creation
	}
	creation.Model = candidate
	req.Creation = &creation
	return true
}

// seedOpencodeDeps copies the main checkout's untracked .opencode
// dependencies and their .gitignore into a fresh worktree. OpenCode runs an
// npm install for any config dir without node_modules and, with plugins
// configured, holds session creation on it (~2.5s); a present node_modules
// whose lock lists the plugin package is skipped. Best-effort: a failure only
// costs that install.
//
// Only a real, checked-out .opencode directory is seeded (a tracked symlink
// could redirect writes outside the worktree), existing entries are never
// replaced, and everything is staged first so a failed copy publishes nothing.
func seedOpencodeDeps(ctx context.Context, repoRoot, worktree string, creation *platforms.CreationIdentity) {
	src, dst := filepath.Join(repoRoot, ".opencode"), filepath.Join(worktree, ".opencode")
	if _, err := os.Stat(filepath.Join(src, "node_modules")); err != nil {
		return
	}
	if fi, err := os.Lstat(dst); err != nil || !fi.IsDir() {
		return
	}
	var names []string
	for _, name := range []string{"node_modules", ".gitignore", "package.json", "package-lock.json"} {
		_, srcErr := os.Stat(filepath.Join(src, name))
		_, dstErr := os.Lstat(filepath.Join(dst, name))
		if srcErr == nil && errors.Is(dstErr, fs.ErrNotExist) {
			names = append(names, name)
		}
	}
	if len(names) == 0 || names[0] != "node_modules" {
		return
	}
	stage, err := os.MkdirTemp(dst, ".ocman-seed-")
	if err != nil {
		return
	}
	defer func() { _ = os.RemoveAll(stage) }()
	for _, name := range names {
		// -c clones on APFS (falls back to a copy); -R keeps symlinks as links.
		args := []string{"-R", filepath.Join(src, name), filepath.Join(stage, name)}
		if runtime.GOOS == "darwin" {
			args = append([]string{"-c"}, args...)
		}
		if out, err := exec.CommandContext(ctx, "cp", args...).CombinedOutput(); err != nil {
			entry := log.WithContext(ctx).WithError(err).WithField("output", string(out))
			if creation != nil && creation.SessionID != "" {
				entry = entry.WithField("session_id", creation.SessionID)
			}
			entry.Debug("worktree: seeding .opencode dependencies")
			return
		}
	}
	// node_modules lands first and the lock last: a tree without its lock
	// still makes OpenCode reinstall rather than trust it.
	for _, name := range names {
		if _, err := os.Lstat(filepath.Join(dst, name)); !errors.Is(err, fs.ErrNotExist) {
			return
		}
		if err := os.Rename(filepath.Join(stage, name), filepath.Join(dst, name)); err != nil {
			return
		}
	}
}

// worktreeNamer picks the platform's naming call: OpenCode's title agent on
// the project instance, else the adapter's own (Claude: `claude -p` on Haiku).
func (h *Host) worktreeNamer(platform, port string) func(context.Context, string, string) (string, error) {
	if platform == string(platforms.OpenCodeID) {
		return func(ctx context.Context, dir, prompt string) (string, error) {
			return opencode.WorktreeName(ctx, port, dir, prompt)
		}
	}
	return h.deps.WorktreeNamers[platform]
}

// nameWorktree asks the small model for a descriptive name and renames the
// provisional branch. Best-effort: on any failure the provisional name stays.
func (h *Host) nameWorktree(ctx context.Context, namer func(context.Context, string, string) (string, error), sessionID, repoRoot, branch, suffix, prompt string) {
	entry := log.WithContext(ctx).WithFields(log.Fields{"session_id": sessionID, "branch": branch})
	name, err := namer(ctx, repoRoot, prompt)
	if err != nil {
		var namingErr *opencode.WorktreeNameError
		if errors.As(err, &namingErr) {
			entry = entry.WithField("helper_session_id", namingErr.HelperSessionID)
		}
		entry.WithError(err).Warn("worktree: keeping provisional name")
		return
	}
	renamed := name + "-" + suffix
	if err := git.RenameBranch(ctx, repoRoot, branch, renamed); err != nil {
		entry.WithError(err).Warn("worktree: renaming provisional branch")
	}
}
