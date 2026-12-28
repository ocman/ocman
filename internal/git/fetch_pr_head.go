package git

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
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
	unlock, err := lockPR(ctx, repoRoot, prNumber)
	if err != nil {
		return "", err
	}
	defer unlock()
	branch := fmt.Sprintf("ocman/pr-%d", prNumber)
	// refs/ocman/pr-N is the PR head the branch was last brought to. It tells
	// commits that came from the PR apart from those an agent made here, so it
	// moves only after the branch: a refused update must not lose that record.
	incoming := "refs/ocman/incoming/pr-" + strconv.Itoa(prNumber)
	tracked := "refs/ocman/pr-" + strconv.Itoa(prNumber)
	// A launch cut off between the two leaves the branch at the last fetched
	// head. Record that now: the fetch overwrites the only proof of it.
	if last := fetchedCommit(ctx, repoRoot, incoming); last != "" && last == fetchedCommit(ctx, repoRoot, "refs/heads/"+branch) {
		if err := recordPRHead(ctx, repoRoot, tracked, last); err != nil {
			return "", err
		}
	}
	refspec := fmt.Sprintf("+refs/pull/%d/head:%s", prNumber, incoming)
	if err := gitexec.Command(ctx, "-C", repoRoot, "fetch", "--", remoteName, refspec).Run(); err != nil {
		return "", fmt.Errorf("git fetch PR head: %w", err)
	}
	head := fetchedCommit(ctx, repoRoot, incoming)
	if head == "" {
		return "", errors.New("git fetch PR head: no commit was fetched")
	}
	previous := fetchedCommit(ctx, repoRoot, tracked)
	tip := fetchedCommit(ctx, repoRoot, "refs/heads/"+branch)
	fromPR := previous != "" && tip != "" && isAncestor(ctx, repoRoot, tip, previous)
	// A branch ahead of the PR may hold commits that the PR dropped: always when
	// it contains a recorded head that the PR no longer does, and possibly when
	// no head was recorded (a branch from an older ocman).
	onlyLocal := previous != "" && (isAncestor(ctx, repoRoot, previous, head) || !isAncestor(ctx, repoRoot, previous, tip))
	switch {
	case tip == head, onlyLocal && !fromPR && isAncestor(ctx, repoRoot, head, tip):
		// Up to date, or ahead with local commits.
	case tip != "" && !fromPR && !isAncestor(ctx, repoRoot, tip, head):
		return "", ErrPRBranchDiverged
	default:
		args := []string{"-C", repoRoot, "branch", "--no-track"}
		if tip != "" {
			args = append(args, "--force") // git still refuses a checked-out branch
		}
		if err := gitexec.Command(ctx, append(args, branch, head)...).Run(); err != nil {
			return "", fmt.Errorf("update PR branch: %w", err)
		}
	}
	if err := recordPRHead(ctx, repoRoot, tracked, head); err != nil {
		return "", err
	}
	return branch, nil
}

// prLocks holds one lock per repository and PR: launches from any of its
// worktrees share the branch and refs, and all run in the owner's process.
var prLocks sync.Map

func lockPR(ctx context.Context, repoRoot string, prNumber int) (unlock func(), err error) {
	repo := repoRoot
	if out, err := gitexec.Command(ctx, "-C", repoRoot, "rev-parse", "--path-format=absolute", "--git-common-dir").Output(); err == nil {
		repo = strings.TrimSpace(string(out))
	}
	value, _ := prLocks.LoadOrStore(repo+"\x00"+strconv.Itoa(prNumber), make(chan struct{}, 1))
	lock := value.(chan struct{})
	select {
	case lock <- struct{}{}:
		return func() { <-lock }, nil
	case <-ctx.Done():
		return nil, fmt.Errorf("waiting for another launch of this PR: %w", ctx.Err())
	}
}

func recordPRHead(ctx context.Context, repoRoot, ref, head string) error {
	if err := gitexec.Command(ctx, "-C", repoRoot, "update-ref", ref, head).Run(); err != nil {
		return fmt.Errorf("record PR head: %w", err)
	}
	return nil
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
