package git

import (
	"context"
	"fmt"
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

// FetchPRHead fetches the standard GitHub/Forgejo pull ref into a stable local branch.
func FetchPRHead(ctx context.Context, repoRoot, remoteName string, prNumber int) (string, error) {
	if repoRoot == "" || remoteName == "" || prNumber <= 0 {
		return "", fmt.Errorf("fetch PR head requires repoRoot, remoteName, prNumber > 0")
	}
	ctx, cancel := context.WithTimeout(ctx, fetchPRHeadTimeout)
	defer cancel()
	branch := fmt.Sprintf("ocman/pr-%d", prNumber)
	refspec := fmt.Sprintf("+refs/pull/%d/head:refs/heads/%s", prNumber, branch)
	err := gitexec.Command(ctx, "-C", repoRoot, "fetch", "--", remoteName, refspec).Run()
	if err != nil {
		return "", fmt.Errorf("git fetch PR head: %w", err)
	}
	return branch, nil
}
