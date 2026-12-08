package prworkflow

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/ocman/ocman/internal/forge"
	"github.com/ocman/ocman/internal/forge/forgehttp"
	"github.com/ocman/ocman/internal/forge/github"
	"github.com/ocman/ocman/internal/httpx"
	"github.com/ocman/ocman/internal/platforms"
)

func prMetadataContext(ctx context.Context, q url.Values, refresh bool) context.Context {
	if refresh {
		return github.WithRefresh(ctx)
	}
	if q.Get("sidebar") == "1" && q.Get("revalidate") == "true" {
		return forgehttp.WithFreshReads(github.WithRevalidation(ctx))
	}
	return github.WithCache(ctx)
}

func limitSidebarMetadata(links []Link, q url.Values) []Link {
	if limit, err := strconv.Atoi(q.Get("limit")); err == nil && limit > 0 && limit < len(links) {
		return links[:limit]
	}
	return links
}

func (l *Link) markMetadataUnavailable() {
	l.MetadataUnavailable = true
	if l.LastError == "" {
		l.LastError = "Could not refresh PR metadata. Showing the last saved status."
	}
}

func (m *Module) writeSavedLinks(w http.ResponseWriter, r *http.Request, t Target) {
	links, err := m.links(r.Context(), t.Platform, t.SessionID)
	if err != nil {
		http.Error(w, "Could not load linked PRs", http.StatusInternalServerError)
		return
	}
	httpx.WriteJSON(w, map[string]any{"pullRequests": filterLinks(links, r.URL.Query())})
}

func remoteSidebarTarget(r *http.Request) (Target, bool) {
	q := r.URL.Query()
	platform := q.Get("platform")
	owner, _ := platforms.SplitPlatformID(platform)
	return Target{Platform: platform, RemoteID: owner, SessionID: r.PathValue("id")}, owner != "" && q.Get("sidebar") == "1"
}

func (m *Module) remoteSidebarLinks(w http.ResponseWriter, t Target) ([]Link, bool) {
	if m.d.SidebarLinks != nil {
		if snapshot, ready := m.d.SidebarLinks(t.Platform); ready {
			links := []Link{}
			for _, row := range snapshot {
				if row.SessionID == t.SessionID && row.Number > 0 && forge.ValidRepo(row.Remote.Repo) {
					links = append(links, Link{Platform: t.Platform, RemoteID: t.RemoteID, SessionID: t.SessionID, Directory: row.Directory,
						Remote: row.Remote, Number: row.Number, PR: row.PR, Watching: row.Watching, LastError: row.LastError})
				}
			}
			return links, true
		}
	}
	http.Error(w, "PR sidebar links unavailable", http.StatusServiceUnavailable)
	return nil, false
}

func (m *Module) listRemoteSidebar(w http.ResponseWriter, r *http.Request, t Target) {
	links, ok := m.remoteSidebarLinks(w, t)
	if !ok {
		return
	}
	q := r.URL.Query()
	links = filterLinks(links, q)
	if q.Get("snapshot") == "true" {
		httpx.WriteJSON(w, map[string]any{"pullRequests": links})
		return
	}
	refresh := refreshRequested(q)
	if !refresh {
		links = limitSidebarMetadata(links, q)
	}
	ctx, cancel := context.WithTimeout(prMetadataContext(r.Context(), q, refresh), 10*time.Second)
	defer cancel()
	for i := range links {
		l := &links[i]
		if f, ok := m.d.ResolveForge(l.Remote); ok {
			if pr, err := f.LookupPR(ctx, l.Remote.Repo, l.Number); err == nil {
				l.PR = pr
				continue
			}
		}
		l.markMetadataUnavailable()
	}
	httpx.WriteJSON(w, map[string]any{"pullRequests": links})
}

func (m *Module) sidebarLinksOperation(w http.ResponseWriter, r *http.Request, platform string) {
	links, err := m.platformLinks(r.Context(), platform)
	if err != nil {
		http.Error(w, "Could not read PR sidebar links", http.StatusInternalServerError)
		return
	}
	result := make([]platforms.PullRequestSidebarLink, 0, len(links))
	for _, l := range links {
		l.PR.Body = "" // the linked card doesn't render the description
		l.Remote.URL = ""
		result = append(result, platforms.PullRequestSidebarLink{SessionID: l.SessionID, Directory: l.Directory,
			Remote: l.Remote, Number: l.Number, PR: l.PR, Watching: l.Watching, LastError: l.LastError})
	}
	httpx.WriteJSON(w, result)
}
