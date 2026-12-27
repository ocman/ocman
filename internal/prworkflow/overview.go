package prworkflow

import (
	"cmp"
	"context"
	"net/http"
	"slices"
	"sort"
	"sync"
	"time"

	"github.com/ocman/ocman/internal/forge"
	"github.com/ocman/ocman/internal/forge/forgehttp"
	"github.com/ocman/ocman/internal/httpx"
	"github.com/ocman/ocman/internal/module"
	"github.com/ocman/ocman/internal/platforms"
)

const (
	// overviewStatusAge and the check ages below apply only while someone
	// has the overview open: each read refreshes what is older than this.
	overviewStatusAge    = 5 * time.Minute
	overviewPendingAge   = 45 * time.Second
	overviewFailedAge    = 5 * time.Minute
	overviewSettledAge   = 15 * time.Minute
	overviewForcedAge    = 15 * time.Second
	overviewStaleAfter   = 14 * 24 * time.Hour
	overviewRefreshBatch = 40
)

// Machine is a remote owner with the platforms it currently serves.
type Machine struct {
	ID, Name  string
	Platforms []string
}

type overviewSession struct {
	Platform   string `json:"platform"`
	SessionID  string `json:"sessionId"`
	Title      string `json:"title"`
	Directory  string `json:"directory"`
	RemoteID   string `json:"remoteId"`
	RemoteName string `json:"remoteName,omitempty"`
	Watching   bool   `json:"watching"`
}

type overviewChecks struct {
	State  forge.CIState `json:"state"`
	Failed []string      `json:"failed"`
	Total  int           `json:"total"`
	Done   int           `json:"done"`
}

// overviewPR is one unfinished PR with every session linked to it.
type overviewPR struct {
	Remote   forge.Remote      `json:"remote"`
	Number   int               `json:"number"`
	PR       forge.PR          `json:"pr"`
	Checks   *overviewChecks   `json:"checks,omitempty"`
	Sessions []overviewSession `json:"sessions"`

	key   string
	local []Link
}

type overviewCheckEntry struct {
	sha    string
	at     time.Time
	checks *overviewChecks // nil until a read succeeds
}

// overviewState remembers forge reads made for the overview. It is not
// persisted: opening the page after a restart reads the checks again.
type overviewState struct {
	mu      sync.Mutex
	running bool
	status  map[string]time.Time
	checks  map[string]overviewCheckEntry
}

func newOverviewState() *overviewState {
	return &overviewState{status: map[string]time.Time{}, checks: map[string]overviewCheckEntry{}}
}

// overview lists every unfinished linked PR across projects and machines from
// saved state, so a slow forge or owner never delays it. Outdated statuses and
// checks are then read in the background and announced by MetadataUpdated.
func (m *Module) overview(w http.ResponseWriter, r *http.Request) {
	links, err := m.readLinks(r.Context(), "")
	if err != nil {
		httpx.ServerError(w, "loading linked PRs", err)
		return
	}
	prs := map[string]*overviewPR{}
	for _, l := range links {
		// A closed PR may have been reopened since its link was saved.
		if l.PR.Status == "closed" {
			l.PR = m.latestObserved(r.Context(), l)
		}
		if l.PR.Status == "merged" || l.PR.Status == "closed" {
			continue
		}
		l.Platform = m.currentPlatform(r.Context(), l)
		title := ""
		// A remote owner's titles come from its snapshot, never from a live read.
		if owner, _ := platforms.SplitPlatformID(l.Platform); owner == "" && m.d.SessionTitle != nil {
			title = m.d.SessionTitle(r.Context(), l.Platform, l.SessionID)
		}
		p := addOverviewLink(prs, l, title, "")
		p.local = append(p.local, l)
	}
	unavailable, err := m.addRemoteOverview(r.Context(), prs)
	if err != nil {
		httpx.ServerError(w, "reading connected machines", err)
		return
	}
	rows := make([]*overviewPR, 0, len(prs))
	for key, p := range prs {
		p.PR = m.latestObserved(r.Context(), Link{Remote: p.Remote, Number: p.Number, PR: p.PR})
		if p.PR.Status == "merged" || p.PR.Status == "closed" {
			continue
		}
		p.key, p.PR.Body = key, ""
		p.Checks = m.overviewState.checksFor(key, p.PR.HeadSHA)
		rows = append(rows, p)
	}
	sort.Slice(rows, func(i, j int) bool {
		if !rows[i].PR.UpdatedAt.Equal(rows[j].PR.UpdatedAt) {
			return rows[i].PR.UpdatedAt.After(rows[j].PR.UpdatedAt)
		}
		return rows[i].key < rows[j].key
	})
	// Copy first: the refresh reads rows after this response is written.
	refreshing := m.startOverviewRefresh(append([]*overviewPR(nil), rows...), refreshRequested(r.URL.Query()))
	httpx.WriteJSON(w, map[string]any{"pullRequests": rows, "unavailableMachines": unavailable, "refreshing": refreshing})
}

// latestObserved returns the cached PR unless l's own copy is newer.
func (m *Module) latestObserved(ctx context.Context, l Link) forge.PR {
	if entry, ok := m.cachedPRStatus(ctx, l); ok && (entry.pr.Status == "merged" || !entry.pr.UpdatedAt.Before(l.PR.UpdatedAt)) {
		return entry.pr
	}
	return l.PR
}

func addOverviewLink(prs map[string]*overviewPR, l Link, title, machine string) *overviewPR {
	key := prStatusURL(l)
	p := prs[key]
	if p == nil {
		p = &overviewPR{Remote: l.Remote, Number: l.Number, PR: l.PR}
		p.Remote.Name, p.Remote.URL = "", ""
		prs[key] = p
	} else if l.PR.UpdatedAt.After(p.PR.UpdatedAt) {
		p.PR = l.PR
	}
	for i := range p.Sessions {
		known := &p.Sessions[i]
		if known.Platform == l.Platform && known.SessionID == l.SessionID {
			// A legacy hub row also present in its owner's snapshot.
			known.Title, known.RemoteName = cmp.Or(known.Title, title), cmp.Or(known.RemoteName, machine)
			return p
		}
	}
	p.Sessions = append(p.Sessions, overviewSession{Platform: l.Platform, SessionID: l.SessionID, Title: title,
		Directory: l.Directory, RemoteID: l.RemoteID, RemoteName: machine, Watching: l.Watching})
	return p
}

// addRemoteOverview adds the hub's synced snapshots and names the machines
// whose links could not be read.
func (m *Module) addRemoteOverview(ctx context.Context, prs map[string]*overviewPR) ([]string, error) {
	unavailable := []string{}
	if m.d.Machines == nil || m.d.SidebarLinks == nil {
		return unavailable, nil
	}
	machines, err := m.d.Machines(ctx)
	if err != nil {
		return nil, err
	}
	for _, machine := range machines {
		complete := len(machine.Platforms) > 0
		for _, platform := range machine.Platforms {
			rows, status := m.d.SidebarLinks(platform)
			if status != platforms.PRSidebarReady {
				complete = false
				continue
			}
			for _, row := range rows {
				if row.Number <= 0 || !forge.ValidRepo(row.Remote.Repo) || row.PR.Status == "merged" || row.PR.Status == "closed" {
					continue
				}
				addOverviewLink(prs, Link{Platform: platform, SessionID: row.SessionID, Directory: row.Directory, RemoteID: machine.ID,
					Remote: row.Remote, Number: row.Number, PR: row.PR, Watching: row.Watching}, row.Title, machine.Name)
			}
		}
		if !complete {
			unavailable = append(unavailable, machine.Name)
		}
	}
	return unavailable, nil
}

func (s *overviewState) checksFor(key, sha string) *overviewChecks {
	s.mu.Lock()
	defer s.mu.Unlock()
	if entry := s.checks[key]; entry.sha == sha {
		return entry.checks
	}
	return nil
}

// checksDue reports whether the checks of p's head need another read.
func (s *overviewState) checksDue(p *overviewPR, now time.Time, force bool) bool {
	if p.PR.HeadSHA == "" {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	entry, ok := s.checks[p.key]
	if !ok || entry.sha != p.PR.HeadSHA {
		return true
	}
	age := overviewSettledAge
	switch {
	case force:
		age = overviewForcedAge
	case now.Sub(p.PR.UpdatedAt) > overviewStaleAfter:
		age = statusRefreshAge
	case entry.checks == nil || entry.checks.State == forge.CIStateFailure:
		age = overviewFailedAge
	case entry.checks.State == forge.CIStatePending:
		age = overviewPendingAge
	}
	return now.Sub(entry.at) >= age
}

func (m *Module) overviewStatusDue(ctx context.Context, p *overviewPR, now time.Time, force bool) bool {
	age := overviewStatusAge
	if force {
		age = overviewForcedAge
	} else if now.Sub(p.PR.UpdatedAt) > overviewStaleAfter {
		age = statusRefreshAge
	}
	m.overviewState.mu.Lock()
	at := m.overviewState.status[p.key]
	m.overviewState.mu.Unlock()
	if now.Sub(at) < age {
		return false
	}
	entry, ok := m.cachedPRStatus(ctx, Link{Remote: p.Remote, Number: p.Number})
	return !ok || now.Sub(time.UnixMilli(entry.next.Int64).Add(-sidebarMetadataTTL)) >= age
}

// lastTried is when the oldest of p's due reads was last attempted.
func (s *overviewState) lastTried(p *overviewPR, status, checks bool) time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry := s.checks[p.key]
	if entry.sha != p.PR.HeadSHA {
		entry.at = time.Time{}
	}
	if !checks || (status && s.status[p.key].Before(entry.at)) {
		return s.status[p.key]
	}
	return entry.at
}

// startOverviewRefresh reads outdated rows in the background, one run at a
// time. It reports whether a run is active.
func (m *Module) startOverviewRefresh(rows []*overviewPR, force bool) bool {
	if m.d.ResolveForge == nil {
		return false
	}
	s := m.overviewState
	s.mu.Lock()
	if s.running {
		s.mu.Unlock()
		return true
	}
	s.running = true
	s.mu.Unlock()
	stop := func() { s.mu.Lock(); s.running = false; s.mu.Unlock() }

	now := m.now()
	type dueRow struct {
		p     *overviewPR
		tried time.Time // zero when never read
	}
	var due []dueRow
	for _, p := range rows {
		if m.pausedUntil(watchHost(Link{Remote: p.Remote})).After(now) {
			continue
		}
		status, checks := m.overviewStatusDue(context.Background(), p, now, force), s.checksDue(p, now, force)
		if status || checks {
			due = append(due, dueRow{p, s.lastTried(p, status, checks)})
		}
	}
	if len(due) == 0 {
		stop()
		return false
	}
	// Longest waiting first, then in display order, so PRs that come due on
	// every poll cannot keep the others out of the batch.
	slices.SortStableFunc(due, func(a, b dueRow) int { return a.tried.Compare(b.tried) })
	hosts := map[string][]*overviewPR{}
	for _, d := range due[:min(len(due), overviewRefreshBatch)] {
		host := watchHost(Link{Remote: d.p.Remote})
		hosts[host] = append(hosts[host], d.p)
	}
	started := m.sidebar.workers.Go(func(ctx context.Context) {
		var wg sync.WaitGroup
		for _, group := range hosts {
			wg.Go(func() {
				module.RunWithRecover("pr-overview", func() { m.refreshOverviewHost(ctx, group, force) })
			})
		}
		wg.Wait()
		stop()
		if ctx.Err() == nil && m.d.MetadataUpdated != nil {
			m.d.MetadataUpdated(nil)
		}
	})
	if !started {
		stop()
	}
	return started
}

// refreshOverviewHost reads one host's rows in order. An unusable host still
// counts as read, so an open page does not retry it at once.
func (m *Module) refreshOverviewHost(ctx context.Context, rows []*overviewPR, force bool) {
	f := m.statusForge(ctx, Link{Remote: rows[0].Remote, Number: rows[0].Number})
	for _, p := range rows {
		if ctx.Err() != nil {
			return
		}
		now := m.now()
		pr := p.PR
		if m.overviewStatusDue(ctx, p, now, force) {
			m.overviewState.mu.Lock()
			m.overviewState.status[p.key] = now
			m.overviewState.mu.Unlock()
			if f != nil {
				if read, err := m.lookupStatus(ctx, Link{Remote: p.Remote, Number: p.Number, PR: p.PR}); err == nil {
					pr = read
					m.saveStatus(ctx, m.ownedHere(ctx, p.local), pr)
				} else if m.overviewHostFailed(p, err) {
					f = nil
				}
			}
		}
		current := &overviewPR{key: p.key, PR: pr}
		if pr.Status == "merged" || pr.Status == "closed" || !m.overviewState.checksDue(current, now, force) {
			continue
		}
		var checks *overviewChecks
		if f != nil {
			read, err := m.readOverviewChecks(ctx, f, p.Remote.Repo, pr.HeadSHA)
			if err != nil && m.overviewHostFailed(p, err) {
				f = nil
			}
			checks = read
		}
		m.overviewState.saveChecks(p.key, pr.HeadSHA, checks, now)
	}
}

// overviewHostFailed reports whether to leave p's host alone for this run.
func (m *Module) overviewHostFailed(p *overviewPR, err error) bool {
	if isRateLimited(err) {
		m.pauseHost(watchHost(Link{Remote: p.Remote}), err)
		return true
	}
	return !isNotFound(err)
}

func (m *Module) readOverviewChecks(ctx context.Context, f forge.Forge, repo, sha string) (*overviewChecks, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	ci, rl, err := f.Checks(ctx, repo, sha)
	if err != nil {
		return nil, err
	}
	if rl.Limited || rl.Stale {
		rl.Limited = true
		return nil, &forgehttp.ResponseError{Status: http.StatusTooManyRequests, RateLimit: rl}
	}
	result := &overviewChecks{State: ci.State, Failed: []string{}, Total: len(ci.Checks)}
	for _, c := range ci.Checks {
		if c.State == forge.CIStateFailure {
			result.Failed = append(result.Failed, c.Name)
		}
		if c.State == forge.CIStateFailure || c.State == forge.CIStateSuccess {
			result.Done++
		}
	}
	return result, nil
}

// saveChecks keeps the last good result for the same commit when a read fails.
func (s *overviewState) saveChecks(key, sha string, checks *overviewChecks, at time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if previous := s.checks[key]; checks == nil && previous.sha == sha {
		checks = previous.checks
	}
	s.checks[key] = overviewCheckEntry{sha: sha, at: at, checks: checks}
}
