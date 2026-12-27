package forgejo

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/ocman/ocman/internal/forge"
)

const (
	maxStatusPages = 20
	// minStatusPage is below any page size a server would be configured with
	// (the default is 30, whatever limit asks for), so a shorter page is the
	// last one and small CI setups cost a single request.
	minStatusPage = 10
)

// Checks returns the combined CI/build status for a commit via
// Forgejo/Gitea's combined commit-status endpoint
// (/repos/{repo}/commits/{sha}/status). Each entry in the response's
// `statuses` array becomes a forge.Check; the overall state is rolled
// up via forge.RollUp. A commit with no statuses comes back as
// CIStateUnknown with no checks (not an error).
//
// Implements forge.Forge.Checks.
func (c *Client) Checks(ctx context.Context, repo, sha string) (forge.CIStatus, forge.RateLimit, error) {
	if sha == "" {
		return forge.CIStatus{State: forge.CIStateUnknown}, forge.RateLimit{}, nil
	}

	checks := []forge.Check{}
	seen := map[string]bool{}
	for page := 1; ; page++ {
		// A partial list can hide a failing check, so never report one.
		if page > maxStatusPages {
			return forge.CIStatus{}, forge.RateLimit{}, fmt.Errorf("forgejo %s@%s: commit statuses exceed the pagination limit", repo, sha)
		}
		path := fmt.Sprintf("/api/v1/repos/%s/commits/%s/status?limit=50&page=%d", repo, sha, page)
		body, rl, status, err := c.fetch(ctx, path)
		if err != nil {
			return forge.CIStatus{}, rl, err
		}
		if status == http.StatusTooManyRequests || status == http.StatusNotFound {
			return forge.CIStatus{State: forge.CIStateUnknown}, rl, nil
		}
		if status != http.StatusOK {
			return forge.CIStatus{}, rl, fmt.Errorf("forgejo %s: status %d", path, status)
		}
		var raw struct {
			Statuses []struct {
				Status    string `json:"status"` // success | skipped | pending | failure | error | warning
				Context   string `json:"context"`
				TargetURL string `json:"target_url"`
			} `json:"statuses"`
		}
		if err := json.Unmarshal(body, &raw); err != nil {
			return forge.CIStatus{}, rl, fmt.Errorf("decoding commit status: %w", err)
		}
		added := false
		for _, s := range raw.Statuses {
			if seen[s.Context] { // one status per context; a repeat means page was ignored
				continue
			}
			seen[s.Context], added = true, true
			checks = append(checks, forge.Check{Name: s.Context, State: fjStatusState(s.Status), URL: s.TargetURL})
		}
		if !added || len(raw.Statuses) < minStatusPage {
			return forge.CIStatus{State: forge.RollUp(checks), Checks: checks}, rl, nil
		}
	}
}

// fjStatusState maps a Forgejo/Gitea commit-status state to a CIState.
func fjStatusState(state string) forge.CIState {
	switch state {
	case "success", "skipped":
		return forge.CIStateSuccess
	case "pending", "running":
		return forge.CIStatePending
	case "failure", "error":
		return forge.CIStateFailure
	case "warning":
		// Warnings don't block; treat as success so they don't show red.
		return forge.CIStateSuccess
	default:
		return forge.CIStateUnknown
	}
}
