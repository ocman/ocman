// Package forge provides forge-agnostic types and the Forge interface
// that the PR/Issue sidebar handlers code against. Per-forge clients
// (GitHub, Forgejo) live in internal/forge/<name> and expose
// adapters that satisfy this interface.
//
// The package intentionally has no HTTP code: it owns types and a
// few pure helpers (the prompt-template renderer, upstream detection).
// All network IO is the caller's responsibility, supplied via the
// Forge interface.
package forge

import (
	"context"
	"errors"
	"time"
)

// RemoteType identifies which kind of forge a git remote points at.
type RemoteType string

const (
	RemoteTypeGitHub  RemoteType = "github"
	RemoteTypeForgejo RemoteType = "forgejo"
)

// Remote describes one git remote of a project, classified by host
// type and parsed into the owner/name pair used by forge APIs.
type Remote struct {
	// Name is the local git remote name (e.g. "origin", "upstream").
	Name string `json:"remote"`
	// URL is the raw URL from `git remote -v` (HTTPS or SSH form).
	URL string `json:"url,omitempty"`
	// Host is the parsed host (e.g. "github.com", "code.example.com").
	Host string `json:"host"`
	// Type is the forge classification.
	Type RemoteType `json:"type"`
	// Repo is "owner/name", the canonical form forge APIs use.
	Repo string `json:"repo"`
}

// Label is a forge label attached to a PR or Issue.
type Label struct {
	Name  string `json:"name"`
	Color string `json:"color,omitempty"`
}

// User is a forge user reference (author, assignee, reviewer).
type User struct {
	Login     string `json:"login"`
	AvatarURL string `json:"avatarUrl,omitempty"`
}

// PR is the normalised shape of a pull/merge request returned by
// any Forge implementation.
type PR struct {
	BaseBranch         string    `json:"baseBranch,omitempty"`
	Number             int       `json:"number"`
	Title              string    `json:"title"`
	Body               string    `json:"body"`
	Author             string    `json:"author"`
	Status             string    `json:"status"`              // "open" | "draft" | "merged" | "closed"
	Mergeable          *bool     `json:"mergeable,omitempty"` // nil when the forge has not computed it
	CreatedAt          time.Time `json:"createdAt,omitzero"`
	UpdatedAt          time.Time `json:"updatedAt"`
	Additions          *int      `json:"additions,omitempty"` // changed lines; nil when the forge did not report them, as in lists
	Deletions          *int      `json:"deletions,omitempty"`
	Labels             []Label   `json:"labels"`
	Assignees          []User    `json:"assignees"`
	RequestedReviewers []User    `json:"requestedReviewers"`
	Branch             string    `json:"branch"`
	URL                string    `json:"url"`
	Host               string    `json:"host"`
	Repo               string    `json:"repo"`
	// HeadSHA is the commit SHA of the PR's head ref. Used to fetch
	// CI/build status via Checks(); empty when the forge did not
	// report it.
	HeadSHA string `json:"headSha,omitempty"`
	// CrossFork is true when the PR's head repo differs from the
	// base repo. Used by FR-9a to gate the worktree-launch
	// confirmation prompt.
	CrossFork bool `json:"crossFork"`
}

// CIState is the rolled-up build/CI status of a commit, normalised
// across forges. It maps the green/yellow/red traffic light the
// sidebar renders.
type CIState string

const (
	// CIStateUnknown means no CI status is available (no checks
	// configured, or the forge didn't report any). Rendered as a
	// neutral/grey dot.
	CIStateUnknown CIState = "unknown"
	// CIStatePending means at least one check is still running and
	// none have failed. Rendered yellow.
	CIStatePending CIState = "pending"
	// CIStateSuccess means every check completed successfully.
	// Rendered green.
	CIStateSuccess CIState = "success"
	// CIStateFailure means at least one check failed, errored, or
	// was cancelled. Rendered red.
	CIStateFailure CIState = "failure"
)

// Check is a single CI check (a commit status context or a check
// run) attached to a commit.
type Check struct {
	Name  string  `json:"name"`
	State CIState `json:"state"`
	// URL links to the check's detail page, when the forge provides
	// one. May be empty.
	URL string `json:"url,omitempty"`
}

// CIStatus is the combined build status of a PR's head commit: an
// overall rolled-up state plus the per-check breakdown the sidebar
// shows on hover/expand.
type CIStatus struct {
	State  CIState `json:"state"`
	Checks []Check `json:"checks"`
}

// RollUp computes the overall CIState from a set of checks using the
// usual precedence: any failure → failure; else any pending → pending;
// else (at least one check, all success) → success; no checks →
// unknown. Adapters call this so the rolled-up state is identical
// across forges.
func RollUp(checks []Check) CIState {
	if len(checks) == 0 {
		return CIStateUnknown
	}
	state := CIStateSuccess
	for _, c := range checks {
		switch c.State {
		case CIStateFailure:
			return CIStateFailure
		case CIStatePending, CIStateUnknown:
			state = CIStatePending
		}
	}
	return state
}

// CheckSummary is a commit's CI status without the individual checks.
type CheckSummary struct {
	State CIState `json:"state"`
	// Failing counts failed checks and Done every check with a result.
	Failing int `json:"failing"`
	Total   int `json:"total"`
	Done    int `json:"done"`
}

// Summarize counts checks and rolls up their state.
func Summarize(checks []Check) CheckSummary {
	s := CheckSummary{State: RollUp(checks), Total: len(checks)}
	for _, c := range checks {
		switch c.State {
		case CIStateFailure:
			s.Failing++
			s.Done++
		case CIStateSuccess:
			s.Done++
		}
	}
	return s
}

// Commit names a commit in a repository (owner/name).
type Commit struct{ Repo, SHA string }

// CheckSummarizer is implemented by forges that can summarize many commits in
// one request. Commits that could not be read are missing from the result.
type CheckSummarizer interface {
	CheckSummaries(ctx context.Context, commits []Commit) (map[Commit]CheckSummary, RateLimit, error)
}

// Issue is the normalised shape of an issue returned by any Forge
// implementation. Issues have no source branch and no requested
// reviewers, so those PR fields are omitted here.
type Issue struct {
	Number    int       `json:"number"`
	Title     string    `json:"title"`
	Body      string    `json:"body"`
	Author    string    `json:"author"`
	Status    string    `json:"status"` // "open" | "closed"
	UpdatedAt time.Time `json:"updatedAt"`
	Labels    []Label   `json:"labels"`
	Assignees []User    `json:"assignees"`
	URL       string    `json:"url"`
	Host      string    `json:"host"`
	Repo      string    `json:"repo"`
}

// CurrentUser identifies the authenticated user on a given host.
// Used to evaluate the "mine" filter (author OR assignee OR (PR)
// requested reviewer).
type CurrentUser struct {
	Host  string `json:"host"`
	Login string `json:"login"`
}

// ListOptions controls how a Forge lists PRs or Issues.
type ListOptions struct {
	// State is one of "open", "closed", "all". An empty string is
	// treated as "open" by adapters.
	State string
	// Mine, when non-empty, narrows the list to items where this
	// login is the author, an assignee, or (for PRs) a requested
	// reviewer. Adapters may delegate to forge-side filters where
	// available and post-filter otherwise.
	Mine string
	// Page is 1-based. 0 is treated as 1 by adapters.
	Page int
	// PerPage caps page size. 0 is treated as a sane default
	// (typically 30) by adapters.
	PerPage int
}

// DefaultPerPage is the page size adapters use when PerPage is zero.
const DefaultPerPage = 30

// WithDefaults fills in the adapter defaults: state "open", page 1 and
// DefaultPerPage rows.
func (o ListOptions) WithDefaults() ListOptions {
	if o.State == "" {
		o.State = "open"
	}
	if o.Page < 1 {
		o.Page = 1
	}
	if o.PerPage <= 0 {
		o.PerPage = DefaultPerPage
	}
	return o
}

// RateLimit captures rate-limit metadata returned by a forge so the
// frontend can show a live countdown (FR-12). An adapter sets
// Limited=true when the forge returned a 429 or a near-zero remaining
// quota; otherwise Limited stays false and ResetAt is the zero value.
type RateLimit struct {
	Limited bool      `json:"limited"`
	Stale   bool      `json:"stale,omitempty"`
	ResetAt time.Time `json:"resetAt,omitempty"`
}

// Forge is the abstraction handlers code against. Two implementations
// exist in v1: a GitHub adapter wrapping internal/forge/github,
// and a Forgejo adapter wrapping internal/forge/forgejo.
//
// All methods accept a context for cancellation/deadline propagation.
// Implementations are expected to be safe for concurrent use.
type Forge interface {
	// Host returns the canonical host this forge targets, matching
	// the Host field of the Remote(s) it serves.
	Host() string

	// ListPRs returns one page of pull/merge requests for the
	// repo (owner/name).
	ListPRs(ctx context.Context, repo string, opts ListOptions) ([]PR, RateLimit, error)
	LookupPR(ctx context.Context, repo string, number int) (PR, error)
	PRApproval(ctx context.Context, repo string, number int) (bool, error)
	ConvertPRToDraft(ctx context.Context, repo string, number int) error

	// ListIssues returns one page of issues for the repo, and how many
	// rows the forge sent for it. A forge can mix pull requests into the
	// page; they are dropped but still count toward a full page.
	ListIssues(ctx context.Context, repo string, opts ListOptions) ([]Issue, int, RateLimit, error)
	LookupIssue(ctx context.Context, repo string, number int) (Issue, error)

	// CurrentUser returns the authenticated user's login. Returns
	// ErrUnauthenticated when no credential is configured.
	CurrentUser(ctx context.Context) (CurrentUser, error)

	// Checks returns the combined CI/build status for a commit
	// (typically a PR's head SHA). Implementations roll up the
	// forge's commit statuses and/or check runs into a single
	// CIState plus the per-check breakdown. A commit with no
	// configured CI returns CIStateUnknown and no checks (not an
	// error).
	Checks(ctx context.Context, repo, sha string) (CIStatus, RateLimit, error)
}

// ErrUnauthenticated is returned by CurrentUser (and may be returned
// by other methods) when the forge has no credential. Handlers turn
// this into a 401-shaped error envelope on the wire.
var ErrUnauthenticated = errors.New("forge: not authenticated")

// ErrRateLimited is returned when the forge responded with 429.
// Adapters set the RateLimit.Limited flag in their list-call return
// values; this error is reserved for methods that don't return a
// RateLimit (e.g. CurrentUser).
var ErrRateLimited = errors.New("forge: rate limited")
