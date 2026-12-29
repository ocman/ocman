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
	if q.Get("sidebar") == "1" {
		// An expired stale fallback must not pass for current metadata: the popup
		// would reuse CI from a head that has since been replaced.
		return forgehttp.WithFreshReads(github.WithCache(ctx))
	}
	return github.WithCache(ctx)
}

func limitSidebarMetadata(links []Link, q url.Values) []Link {
	if limit, err := strconv.Atoi(q.Get("limit")); err == nil && limit > 0 && limit < len(links) {
		return links[:limit]
	}
	return links
}

func (l *Link) applyMetadata(pr forge.PR) {
	// A cached or lagging forge read cannot undo a confirmed merge.
	if l.PR.Status != "merged" || pr.Status == "merged" {
		l.PR = pr
	}
}

// legacyMetadataUnavailableMessage is the warning older owners still put in
// LastError when their lookup fails. MetadataUnavailable now carries that state.
const legacyMetadataUnavailableMessage = "Could not refresh PR metadata. Showing the last saved status."

// markMetadataUnavailable flags the saved status as last known. Clients render
// the flag compactly; LastError stays reserved for real link errors.
func (l *Link) markMetadataUnavailable() {
	l.MetadataUnavailable = true
}

func savedLinksRequested(q url.Values) bool {
	return q.Get("background") == "true" || q.Get("snapshot") == "true"
}

func (m *Module) writeSavedLinks(w http.ResponseWriter, r *http.Request, t Target) {
	links, err := m.targetLinks(r.Context(), t, false)
	if err != nil {
		httpx.Fail(w, "loading linked PRs", err, "Could not load linked PRs", http.StatusInternalServerError)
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

func (m *Module) remoteSidebarLinks(t Target) ([]Link, platforms.PullRequestSidebarStatus) {
	if m.d.SidebarLinks == nil {
		return nil, platforms.PRSidebarUnavailable
	}
	snapshot, status := m.d.SidebarLinks(t.Platform)
	links := []Link{}
	if status == platforms.PRSidebarReady {
		for _, row := range snapshot {
			if row.SessionID == t.SessionID && row.Number > 0 && forge.ValidRepo(row.Remote.Repo) {
				links = append(links, Link{Platform: t.Platform, RemoteID: t.RemoteID, SessionID: t.SessionID, Directory: row.Directory,
					Remote: row.Remote, Number: row.Number, PR: row.PR, Watching: row.Watching, LastError: row.LastError})
			}
		}
	}
	return links, status
}

func (m *Module) listRemoteSidebar(w http.ResponseWriter, r *http.Request, t Target) {
	links, status := m.remoteSidebarLinks(t)
	switch status {
	case platforms.PRSidebarPending, platforms.PRSidebarUnsupported:
		httpx.WriteJSON(w, map[string]any{"pullRequests": links, "snapshotStatus": status})
		return
	case platforms.PRSidebarReady:
		// Only enrich links from an authoritative snapshot.
	default:
		http.Error(w, "PR sidebar links unavailable", http.StatusServiceUnavailable)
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
	if refresh {
		m.refreshRemoteMetadata(prMetadataContext(r.Context(), q, refresh), links, nil)
	} else {
		m.sidebarMetadata(r.Context(), q, links)
	}
	httpx.WriteJSON(w, map[string]any{"pullRequests": links})
}

func (m *Module) refreshRemoteMetadata(ctx context.Context, links []Link, freshMetadata []bool) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	for i := range links {
		l := &links[i]
		if i < len(freshMetadata) && freshMetadata[i] {
			continue
		}
		if l.Number <= 0 || !forge.ValidRepo(l.Remote.Repo) {
			l.markMetadataUnavailable()
			continue
		}
		if pr, err := m.lookupPRMetadata(ctx, *l, true); err == nil {
			l.applyMetadata(pr)
			l.MetadataUnavailable = false
			continue
		}
		l.markMetadataUnavailable()
	}
}

func (m *Module) sidebarLinksOperation(w http.ResponseWriter, r *http.Request, platform string) {
	links, sharing, err := m.readPlatformLinks(r.Context(), platform)
	if err != nil {
		httpx.Fail(w, "reading PR sidebar links", err, "Could not read PR sidebar links", http.StatusInternalServerError)
		return
	}
	created, err := m.sessionsCreated(r.Context(), links)
	if err != nil {
		httpx.Fail(w, "reading session dates", err, "Could not read session dates", http.StatusInternalServerError)
		return
	}
	result := make([]platforms.PullRequestSidebarLink, 0, len(links))
	for _, l := range links {
		l.PR.Body = "" // the linked card doesn't render the description
		l.Remote.URL = ""
		title := ""
		// Finished PRs pile up, so name only the sessions the PRs pane lists.
		if !finished(l.PR) || sharing[prStatusURL(l)] > 1 {
			title = m.sessionTitle(r.Context(), l)
		}
		result = append(result, platforms.PullRequestSidebarLink{Title: title, SessionID: l.SessionID, Directory: l.Directory,
			Remote: l.Remote, Number: l.Number, PR: l.PR, Watching: l.Watching, LastError: l.LastError, SessionCreatedAt: created[l.SessionID]})
	}
	httpx.WriteJSON(w, result)
}
