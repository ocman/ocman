package prworkflow

import (
	"context"
	"net/http"
	"time"

	"github.com/ocman/ocman/internal/forge"
	"github.com/ocman/ocman/internal/forge/forgehttp"
	"github.com/ocman/ocman/internal/forge/github"
	"github.com/ocman/ocman/internal/httpx"
)

// merge runs without m.mu: the forge refuses a second merge of the same PR.
func (m *Module) merge(w http.ResponseWriter, r *http.Request, l Link, expectedHead string) {
	if err := m.checkOwner(r.Context(), l); err != nil {
		httpx.Unavailable(w, err, "Session owner unavailable")
		return
	}
	f, ok := m.d.ResolveForge(l.Remote)
	if !ok {
		http.Error(w, "Forge unavailable", http.StatusServiceUnavailable)
		return
	}
	merger, ok := f.(forge.PRMerger)
	if !ok {
		http.Error(w, "Forge does not support merging", http.StatusNotImplemented)
		return
	}
	ctx, cancel := context.WithTimeout(forgehttp.WithFreshReads(github.WithRefresh(r.Context())), 30*time.Second)
	defer cancel()
	pr, err := f.LookupPR(ctx, l.Remote.Repo, l.Number)
	if err != nil {
		forgeFailed(w, "refreshing PR before merging", err, forge.RateLimit{}, "Could not refresh PR before merging")
		return
	}
	if expectedHead == "" || expectedHead != pr.HeadSHA || pr.Status != "open" || pr.Mergeable == nil || !*pr.Mergeable {
		http.Error(w, "PR changed or is not mergeable. Refresh and try again.", http.StatusConflict)
		return
	}
	ci, rl, err := f.Checks(ctx, l.Remote.Repo, pr.HeadSHA)
	if err != nil || rl.Limited || rl.Stale {
		forgeFailed(w, "verifying PR checks before merging", err, rl, "Could not verify current PR checks")
		return
	}
	if ci.State != forge.CIStateSuccess || len(ci.Checks) == 0 || forge.RollUp(ci.Checks) != forge.CIStateSuccess {
		http.Error(w, "PR checks must be green before merging", http.StatusConflict)
		return
	}
	if err := merger.MergePR(ctx, l.Remote.Repo, l.Number, pr.HeadSHA); err != nil {
		forgeFailed(w, "merging PR", err, forge.RateLimit{}, "Forge refused the merge. Check permissions, branch rules and the default merge method on the PR.")
		return
	}
	pr.Status, pr.Mergeable = "merged", nil
	if err := m.recordMerge(r.Context(), l, pr); err != nil {
		httpx.LogEntry(w).WithError(err).Error("save merged PR links")
		http.Error(w, "PR merged, but its linked status could not be saved. Refresh the linked PRs.", http.StatusInternalServerError)
		return
	}
	l.PR = pr
	l.Watching, l.BackgroundTask, l.Pending, l.LastError = false, false, "", ""
	httpx.WriteJSON(w, l)
}

// recordMerge saves a merge the forge has committed, even if the request was
// canceled or the forge call used up its deadline. It holds m.mu so that a
// watch read being applied cannot write back over the merge, and starts its
// deadline after waiting for it.
func (m *Module) recordMerge(ctx context.Context, l Link, pr forge.PR) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	return m.saveMergedLinks(ctx, l, pr)
}
