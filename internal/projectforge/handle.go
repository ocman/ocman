package projectforge

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	log "github.com/sirupsen/logrus"

	"github.com/ocman/ocman/internal/forge"
	"github.com/ocman/ocman/internal/forge/forgehttp"
	"github.com/ocman/ocman/internal/git"
	"github.com/ocman/ocman/internal/hostsvc"
	"github.com/ocman/ocman/internal/httpx"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/state"
)

// PRHeadFetchTimeout bounds a cross-fork head fetch on the hub and on the
// owner alike.
const PRHeadFetchTimeout = 30 * time.Second

type repositoryRef struct {
	Host string `json:"host"`
	Repo string `json:"repo"`
}

// handleRequest is the body of POST /api/project/handle.
type handleRequest struct {
	Platform string `json:"platform,omitempty"`
	Dir      string `json:"dir"`
	// Remote names the checkout's git remote. Without it, Repository selects it.
	Remote     string         `json:"remote"`
	RemoteID   string         `json:"remoteId,omitempty"`
	Repository *repositoryRef `json:"repository,omitempty"`
	Type       string         `json:"type"`             // "pr" | "issue"
	Number     int            `json:"number"`           // PR or Issue number
	Mode       string         `json:"mode"`             // "session" | "worktree"
	Action     string         `json:"action,omitempty"` // "handle" (default) | a prActions key (pr only)
	FetchHead  bool           `json:"fetchHead,omitempty"`
	// Intent holds the user's own instructions, added below the prompt.
	Intent string `json:"intent,omitempty"`
	// Model is a "[<platform>:]<provider>/<model>" reference. Without Platform
	// it also selects the platform. Empty uses the project's or platform's default.
	Model     string `json:"model,omitempty"`
	Reasoning string `json:"reasoning,omitempty"`

	// requireItem refuses the launch when the item cannot be read. Agents can
	// pass any number, while the dashboard only offers listed items.
	requireItem bool
}

// handleHandle launches a new OpenCode session (or worktree-scoped session)
// on the explicit owner to "handle" a PR or issue.
//
//   - mode=session: render the template, create a session in dir.
//   - mode=worktree, issue: new branch "issue/<n>[-slug]" off the owner's
//     default base.
//   - mode=worktree, PR whose branch is already checked out: create a
//     session in that checkout, as git refuses a second one.
//   - mode=worktree, same-repo PR: attach the head branch.
//   - mode=worktree, cross-fork PR: 409 requires_fetch unless fetchHead,
//     which the user confirms; then the owner fetches it into ocman/pr-<n>.
func (m *Module) handleHandle(w http.ResponseWriter, r *http.Request) {
	var req handleRequest
	if !httpx.ReadJSON(w, r, httpx.MaxRequestBody, &req) {
		return
	}
	m.launch(w, r, req)
}

func (m *Module) launch(w http.ResponseWriter, r *http.Request, req handleRequest) {
	if err := req.validate(); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	httpx.AddLogFields(w, log.Fields{"item": req.Type, "number": req.Number, "mode": req.Mode})
	host, ok := m.Owner(w, req.Dir, req.RemoteID)
	if !ok {
		return
	}
	repoRoot, rem, ok := m.launchCheckout(w, r, host, &req)
	if !ok {
		return
	}
	req.Remote = rem.Name
	httpx.AddLogFields(w, log.Fields{"forge_host": rem.Host, "repo": rem.Repo})
	if req.Repository != nil && (!strings.EqualFold(req.Repository.Host, rem.Host) || !strings.EqualFold(req.Repository.Repo, rem.Repo)) {
		writeListError(w, http.StatusConflict, "upstream_changed", "The checkout's upstream changed. Refresh the PR sidebar before launching.")
		return
	}
	f, ok := m.forgeFor(w, rem)
	if !ok {
		return
	}
	// An unreadable item still launches from the dashboard, with a minimal
	// prompt: the user can recover inside the agent.
	prompt, vars, pr, err := m.renderPrompt(r.Context(), f, rem, req)
	if err != nil && req.requireItem {
		httpx.LogEntry(w).WithFields(forgehttp.FailureFields(err)).Warn("handle: item unreadable; launch refused")
		writeListError(w, http.StatusBadGateway, req.Type+"_unreadable", fmt.Sprintf("Could not read %s #%d on %s/%s. Nothing was started. Check the number and the forge connection, then retry.", req.Type, req.Number, rem.Host, rem.Repo))
		return
	}
	if err != nil {
		httpx.LogEntry(w).WithFields(forgehttp.FailureFields(err)).Warn("handle: render prompt; falling back to minimal")
		prompt = markUntrusted(fallbackPrompt(req, rem, vars))
	}
	prompt = req.withIntent(prompt)
	if rejectClosedFix(w, req, pr) {
		return
	}
	platform, _, err := m.CreatePlatform(r.Context(), host, req.Platform, req.Model)
	if err != nil {
		httpx.Fail(w, "handle: resolve platform", err, err.Error(), http.StatusServiceUnavailable)
		return
	}
	httpx.AddLogFields(w, log.Fields{"platform": platform})
	if m.Registered == nil || !m.Registered(platform) {
		http.Error(w, "platform not registered", http.StatusServiceUnavailable)
		return
	}
	if req.Mode == "session" {
		m.launchSession(w, r, req, host, platform, prompt, pr)
		return
	}
	m.launchWorktree(w, r, req, host, platform, rem, f, repoRoot, prompt, vars, pr)
}

// launchCheckout finds the repository root and git remote to launch from. A
// session can link a PR of another repository, so a launch by Repository moves
// req.Dir to the owner's project for it when the given one has no such remote.
// It writes the error response itself.
func (m *Module) launchCheckout(w http.ResponseWriter, r *http.Request, host hostsvc.Host, req *handleRequest) (string, forge.Remote, bool) {
	byRepository := req.Remote == ""
	repoRoot, remotes, err := m.detectUpstreams(r.Context(), host, req.Dir)
	notARepo := errors.Is(err, git.ErrNotARepo)
	if err == nil || (notARepo && byRepository) {
		if rem, ok := req.findRemote(remotes); ok {
			return repoRoot, rem, true
		}
		if !byRepository {
			http.Error(w, "remote not found among project upstreams", http.StatusNotFound)
			return "", forge.Remote{}, false
		}
		var rem forge.Remote
		var dir string
		dir, repoRoot, rem, err = m.repositoryCheckout(r.Context(), host, *req)
		if err == nil && dir != "" {
			req.Dir = dir
			return repoRoot, rem, true
		}
		if err == nil {
			writeListError(w, http.StatusConflict, "repository_not_found", "The project at "+req.Dir+" has no remote for "+req.Repository.Host+"/"+req.Repository.Repo+", and no other project on its machine has one. Start a session in a checkout of that repository, then try again.")
			return "", forge.Remote{}, false
		}
	} else if notARepo {
		http.Error(w, "dir is not a git repository", http.StatusNotFound)
		return "", forge.Remote{}, false
	}
	httpx.LogEntry(w).WithFields(forgehttp.FailureFields(err)).Warn("handle: detect upstreams")
	http.Error(w, "failed to detect upstreams", http.StatusBadGateway)
	return "", forge.Remote{}, false
}

// repositoryCheckout returns the owner's first known project that still has a
// remote for req.Repository, or an empty dir. The project list can be outdated,
// so each candidate is checked on the owner.
func (m *Module) repositoryCheckout(ctx context.Context, host hostsvc.Host, req handleRequest) (dir, repoRoot string, rem forge.Remote, err error) {
	if m.RepositoryProjects == nil {
		return "", "", forge.Remote{}, nil
	}
	dirs, err := m.RepositoryProjects(ctx, host.RemoteID(), req.Repository.Host, req.Repository.Repo)
	if err != nil {
		return "", "", forge.Remote{}, err
	}
	var failed error
	for _, candidate := range dirs {
		root, remotes, err := m.detectUpstreams(ctx, host, candidate)
		if err != nil {
			if !errors.Is(err, git.ErrNotARepo) {
				failed = err
			}
			continue
		}
		if rem, ok := req.findRemote(remotes); ok {
			return candidate, root, rem, nil
		}
	}
	return "", "", forge.Remote{}, failed
}

// launchSession creates a session in the project directory, no checkout.
func (m *Module) launchSession(w http.ResponseWriter, r *http.Request, req handleRequest, host hostsvc.Host, platform, prompt string, pr *forge.PR) {
	id, ok := m.createSession(w, r, req, host, platform, state.ProjectRootForDirectory(req.Dir), req.Dir)
	if !ok {
		return
	}
	response := map[string]interface{}{"childSessionId": id, "mode": "session", "platform": platform, "remoteId": host.RemoteID()}
	m.linkPR(r.Context(), req, platform, id, req.Dir, pr)
	m.sendPrompt(r.Context(), req, platform, id, prompt, response)
	httpx.WriteJSON(w, response)
}

// createSession ensures the project's runtime and creates a session in dir.
// It writes the error response itself.
func (m *Module) createSession(w http.ResponseWriter, r *http.Request, req handleRequest, host hostsvc.Host, platform, projectRoot, dir string) (string, bool) {
	port := ""
	_, base := platforms.SplitPlatformID(platform)
	ensured, err := host.EnsureRuntime(r.Context(), base, projectRoot)
	if err != nil && base != string(platforms.OpenCodeID) {
		httpx.Fail(w, "handle session: launch runtime", err, "launching runtime: "+err.Error(), http.StatusBadGateway)
		return "", false
	}
	if err == nil && ensured != nil {
		port = ensured.Port()
	}
	created, err := m.Sessions.Create(r.Context(), platform, platforms.CreateSessionRequest{Directory: dir, Port: port, Creation: req.creation()})
	if err != nil {
		httpx.LogEntry(w).WithError(err).Warn("handle session: launch")
		http.Error(w, "launching session: "+err.Error(), http.StatusBadGateway)
		return "", false
	}
	return created.ID, true
}

// launchWorktree creates a worktree session on the owner; the branch
// depends on the item type and whether the PR comes from a fork.
func (m *Module) launchWorktree(
	w http.ResponseWriter, r *http.Request, req handleRequest, host hostsvc.Host, platform string,
	rem forge.Remote, f forge.Forge, repoRoot, prompt string, vars map[string]string, pr *forge.PR,
) {
	var branch string
	newBranch := false
	switch req.Type {
	case "issue":
		// BaseRef stays empty: the owner resolves its default base (AD-16),
		// so the hub never runs git for a remote project.
		branch, newBranch = issueBranchName(req.Number, vars["title"]), true
	case "pr":
		// Use the forge's PR, never the frontend's possibly stale row.
		if pr == nil {
			fetched, err := f.LookupPR(r.Context(), rem.Repo, req.Number)
			if err != nil {
				httpx.LogEntry(w).WithFields(forgehttp.FailureFields(err)).Warn("handle worktree: fetch pr metadata")
				http.Error(w, "failed to read PR metadata: "+err.Error(), http.StatusBadGateway)
				return
			}
			pr = &fetched
			if rejectClosedFix(w, req, pr) {
				return
			}
		}
		if checkout, ok := prCheckout(r.Context(), host, repoRoot, req.Number, pr); ok {
			m.launchInCheckout(w, r, req, host, platform, repoRoot, checkout, prompt, pr)
			return
		}
		branch = pr.Branch
		if pr.CrossFork {
			var ok bool
			if branch, ok = m.fetchForkHead(w, r, req, host, repoRoot); !ok {
				return
			}
		}
	}
	_, base := platforms.SplitPlatformID(platform)
	res, err := host.CreateWorktreeSession(r.Context(), hostsvc.WorktreeSessionRequest{Creation: req.creation(), Platform: base, ProjectDir: repoRoot, Branch: branch, NewBranch: newBranch})
	if err != nil {
		httpx.LogEntry(w).WithError(err).Warn("handle worktree: launch")
		http.Error(w, "launching worktree session: "+err.Error(), http.StatusBadGateway)
		return
	}
	if res == nil || strings.TrimSpace(res.SessionID) == "" || !filepath.IsAbs(res.WorktreePath) || res.Branch != branch {
		httpx.LogEntry(w).WithField("branch", branch).Warn("handle worktree: owner returned no session")
		http.Error(w, "launching worktree session: owner returned no session", http.StatusBadGateway)
		return
	}
	response := map[string]interface{}{
		"childSessionId": res.SessionID, "mode": "worktree", "worktreePath": res.WorktreePath,
		"branch": res.Branch, "platform": platform, "remoteId": host.RemoteID(),
	}
	m.sendPrompt(r.Context(), req, platform, res.SessionID, prompt, response)
	m.linkPR(r.Context(), req, platform, res.SessionID, res.WorktreePath, pr)
	httpx.WriteJSON(w, response)
}

// rejectClosedFix refuses to start fix work on a PR that is no longer open;
// the row the user clicked may be stale.
func rejectClosedFix(w http.ResponseWriter, req handleRequest, pr *forge.PR) bool {
	if pr == nil || !prActions[req.Action].fix || (pr.Status != "merged" && pr.Status != "closed") {
		return false
	}
	writeListError(w, http.StatusConflict, "pr_not_open", "This PR is already "+pr.Status+". Refresh the PR sidebar.")
	return true
}

func forkBranch(number int) string { return fmt.Sprintf("ocman/pr-%d", number) }

// prCheckout finds the owner's checkout that already holds the PR branch.
// A fork's local branch is named after the PR number only, which another
// upstream can share, so it must also be at the head of this PR.
func prCheckout(ctx context.Context, host hostsvc.Host, repoRoot string, number int, pr *forge.PR) (git.Worktree, bool) {
	worktrees, err := host.ListWorktrees(ctx, repoRoot)
	if err != nil {
		log.WithError(err).WithFields(log.Fields{"remote_id": host.RemoteID(), "directory": repoRoot, "number": number}).Warn("handle worktree: list checkouts")
		return git.Worktree{}, false
	}
	branch := pr.Branch
	if pr.CrossFork {
		branch = forkBranch(number)
	}
	for _, wt := range worktrees {
		if branch == "" || wt.Bare || wt.Branch != branch || !filepath.IsAbs(wt.Path) {
			continue
		}
		if pr.CrossFork && (pr.HeadSHA == "" || wt.Head != pr.HeadSHA) {
			continue
		}
		return wt, true
	}
	return git.Worktree{}, false
}

// launchInCheckout creates a session in an existing checkout of the PR branch.
func (m *Module) launchInCheckout(w http.ResponseWriter, r *http.Request, req handleRequest, host hostsvc.Host, platform, repoRoot string, checkout git.Worktree, prompt string, pr *forge.PR) {
	id, ok := m.createSession(w, r, req, host, platform, repoRoot, checkout.Path)
	if !ok {
		return
	}
	response := map[string]interface{}{
		"childSessionId": id, "mode": "worktree", "worktreePath": checkout.Path,
		"branch": checkout.Branch, "platform": platform, "remoteId": host.RemoteID(),
	}
	m.linkPR(r.Context(), req, platform, id, checkout.Path, pr)
	m.sendPrompt(r.Context(), req, platform, id, prompt, response)
	httpx.WriteJSON(w, response)
}

// fetchForkHead asks for confirmation (409 requires_fetch) until the user
// sent fetchHead, then has the owner fetch the PR head into ocman/pr-<n>.
func (m *Module) fetchForkHead(w http.ResponseWriter, r *http.Request, req handleRequest, host hostsvc.Host, repoRoot string) (string, bool) {
	expected := forkBranch(req.Number)
	if !req.FetchHead {
		httpx.WriteJSONStatus(w, http.StatusConflict, map[string]interface{}{
			"error": map[string]interface{}{
				"code":        "requires_fetch",
				"message":     "This PR is from a fork. Fetch pull/" + strconv.Itoa(req.Number) + "/head and create a worktree?",
				"fetchTarget": expected,
			},
		})
		return "", false
	}
	ctx, cancel := context.WithTimeout(r.Context(), PRHeadFetchTimeout)
	fetched, err := host.FetchPRHead(ctx, hostsvc.FetchPRHeadRequest{RepoRoot: repoRoot, Remote: req.Remote, Number: req.Number})
	cancel()
	// A remote owner's error crosses gRPC as text.
	if err != nil && strings.Contains(err.Error(), git.ErrPRBranchDiverged.Error()) {
		writeListError(w, http.StatusConflict, "pr_branch_diverged", "Local branch "+expected+" has commits that are not in this PR. Remove its worktree and rename the branch, then try again.")
		return "", false
	}
	if err != nil {
		// Not the error: git can echo a remote URL that holds credentials.
		httpx.LogEntry(w).WithFields(forgehttp.FailureFields(err)).WithField("git_remote", req.Remote).Warn("handle worktree: fetch pr head failed")
		http.Error(w, "failed to fetch PR head", http.StatusBadGateway)
		return "", false
	}
	if fetched != expected {
		httpx.LogEntry(w).WithFields(log.Fields{"branch": fetched, "expected_branch": expected}).Warn("handle worktree: owner returned unexpected PR branch")
		http.Error(w, "failed to fetch PR head", http.StatusBadGateway)
		return "", false
	}
	return fetched, true
}

// sendPrompt delivers the first prompt; a failure keeps the created session
// and is reported as promptError.
func (m *Module) sendPrompt(ctx context.Context, req handleRequest, platform, sessionID, prompt string, response map[string]interface{}) {
	if err := m.Sessions.SendMessage(ctx, platform, platforms.SendMessageRequest{SessionID: sessionID, Message: prompt, Model: req.Model, Reasoning: req.Reasoning}); err != nil {
		log.WithError(err).WithFields(log.Fields{"platform": platform, "session_id": sessionID}).Warn("handle: send prompt")
		response["promptError"] = "initial prompt was not sent"
		if errors.Is(err, platforms.ErrDeliveryUnconfirmed) {
			response["promptError"] = httpx.UnconfirmedDelivery
		}
	}
}

// findRemote picks the named remote, or the one of Repository when unnamed.
func (r handleRequest) findRemote(remotes []forge.Remote) (forge.Remote, bool) {
	if r.Remote != "" || r.Repository == nil {
		return findRemote(remotes, r.Remote)
	}
	for _, rem := range remotes {
		if strings.EqualFold(rem.Host, r.Repository.Host) && strings.EqualFold(rem.Repo, r.Repository.Repo) {
			return rem, true
		}
	}
	return forge.Remote{}, false
}

// creation carries the chosen model into native session creation. It is nil
// without a choice, which leaves the defaults to the platform.
func (r handleRequest) creation() *platforms.CreationIdentity {
	if r.Model == "" && r.Reasoning == "" {
		return nil
	}
	return &platforms.CreationIdentity{Origin: "user", Model: r.Model, Reasoning: r.Reasoning}
}

func (r handleRequest) withIntent(prompt string) string {
	intent := strings.TrimSpace(r.Intent)
	if intent == "" {
		return prompt
	}
	return strings.TrimRight(prompt, "\n") + "\n\nAdditional instructions from the user:\n\n" + intent
}

func (r handleRequest) validate() error {
	switch {
	case r.Dir == "":
		return errors.New("dir is required")
	case !filepath.IsAbs(r.Dir):
		return errors.New("dir must be an absolute path")
	case strings.TrimSpace(r.RemoteID) == "":
		return errors.New("remoteId is required")
	case r.Remote == "" && (r.Repository == nil || r.Repository.Host == "" || r.Repository.Repo == ""):
		return errors.New("remote or repository is required")
	case r.Type != "pr" && r.Type != "issue":
		return errors.New("type must be 'pr' or 'issue'")
	case r.Number <= 0:
		return errors.New("number must be > 0")
	case r.Mode != "session" && r.Mode != "worktree":
		return errors.New("mode must be 'session' or 'worktree'")
	}
	if r.Action == "" || r.Action == "handle" {
		return nil
	}
	if _, ok := prActions[r.Action]; !ok {
		return errors.New("action must be 'handle', 'review', 'feedback', 'checks' or 'conflicts'")
	}
	if r.Type != "pr" {
		return fmt.Errorf("action '%s' is only valid for type 'pr'", r.Action)
	}
	return nil
}
