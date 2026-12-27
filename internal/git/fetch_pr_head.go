package git

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/ocman/ocman/internal/gitexec"
)

// fetchPRHeadTimeout bounds the network fetch of a PR head ref. It matches
// the clone budget so the first fetch on a large repository is not cut off
// by gitexec's default subprocess deadline. It is a fallback ceiling for
// direct callers without a deadline of their own: production PR launches
// arrive through hub and owner contexts that already cap the fetch far
// shorter, and context deadlines compose to the minimum.
const fetchPRHeadTimeout = 5 * time.Minute

// ErrPRBranchDiverged reports a local PR branch with commits the PR lacks.
var ErrPRBranchDiverged = errors.New("the local PR branch has commits that are not in the PR")

// FetchPRHead fetches the standard GitHub/Forgejo pull ref and brings a
// stable local branch up to it. It returns ErrPRBranchDiverged rather than
// drop commits that exist only on that branch.
func FetchPRHead(ctx context.Context, repoRoot, remoteName string, prNumber int) (string, error) {
	if repoRoot == "" || remoteName == "" || prNumber <= 0 {
		return "", fmt.Errorf("fetch PR head requires repoRoot, remoteName, prNumber > 0")
	}
	ctx, cancel := context.WithTimeout(ctx, fetchPRHeadTimeout)
	defer cancel()
	branch := fmt.Sprintf("ocman/pr-%d", prNumber)
	// The PR's own head is tracked apart from the branch, where an agent may
	// have committed: only a branch without such commits is moved.
	tracked := "refs/ocman/pr-" + strconv.Itoa(prNumber)
	previous := fetchedCommit(ctx, repoRoot, tracked)
	refspec := fmt.Sprintf("+refs/pull/%d/head:%s", prNumber, tracked)
	if err := gitexec.Command(ctx, "-C", repoRoot, "fetch", "--", remoteName, refspec).Run(); err != nil {
		return "", fmt.Errorf("git fetch PR head: %w", err)
	}
	args := []string{"-C", repoRoot, "branch", "--no-track"}
	if tip := fetchedCommit(ctx, repoRoot, "refs/heads/"+branch); tip != "" {
		if isAncestor(ctx, repoRoot, tracked, tip) {
			return branch, nil // up to date, or ahead with local commits
		}
		if !isAncestor(ctx, repoRoot, tip, tracked) && (previous == "" || !isAncestor(ctx, repoRoot, tip, previous)) {
			return "", ErrPRBranchDiverged
		}
		args = append(args, "--force") // git still refuses a checked-out branch
	}
	if err := gitexec.Command(ctx, append(args, branch, tracked)...).Run(); err != nil {
		return "", fmt.Errorf("update PR branch: %w", err)
	}
	return branch, nil
}

// fetchedCommit resolves ref, or returns "" when it does not exist.
func fetchedCommit(ctx context.Context, repoRoot, ref string) string {
	out, err := gitexec.Command(ctx, "-C", repoRoot, "rev-parse", "--verify", "--quiet", ref+"^{commit}").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// isAncestor treats a failed check as "no", which never moves a branch.
func isAncestor(ctx context.Context, repoRoot, ancestor, descendant string) bool {
	return gitexec.Command(ctx, "-C", repoRoot, "merge-base", "--is-ancestor", ancestor, descendant).Run() == nil
}
