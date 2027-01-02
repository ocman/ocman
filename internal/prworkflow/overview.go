package prworkflow

import (
	"cmp"
	"context"
	"errors"
	"fmt"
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
	log "github.com/sirupsen/logrus"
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

// Machine is a remote owner with the platforms it currently serves. Name can
// be its address, so agents are shown AgentName instead.
type Machine struct {
	ID, Name  string
	Platforms []string
	AgentName string
}

type overviewSession struct {
	Platform   string `json:"platform"`
	SessionID  string `json:"sessionId"`
	Title      string `json:"title"`
	Directory  string `json:"directory"`
	RemoteID   string `json:"remoteId"`
	RemoteName string `json:"remoteName,omitempty"`
	Watching   bool   `json:"watching"`
	// Reachable is false while the session's machine is disconnected.
	Reachable bool `json:"reachable"`
}

// overviewLink is one owner's copy of a link; title and machine are set for
// links from a remote snapshot.
type overviewLink struct {
	Link
	title, machine string
	local          bool
	sessionCreated time.Time // zero when unknown; read only for statistics
}

// overviewChecks leaves out the check names, which cost extra forge requests.
// The page reads them when someone opens a PR's checks.
type overviewChecks = forge.CheckSummary

// overviewPR is one unfinished PR with every session linked to it.
type overviewPR struct {
	Remote   forge.Remote      `json:"remote"`
	Number   int               `json:"number"`
	PR       forge.PR          `json:"pr"`
	Checks   *overviewChecks   `json:"checks,omitempty"`
	Sessions []overviewSession `json:"sessions"`
	// NextStep is the group the PR belongs to when the list was read.
	NextStep nextStep `json:"nextStep"`

	key   string
	links []overviewLink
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

// overviewList is one read of the overview. The slices are shared with the
// background refresh, so callers must not change the rows.
type overviewList struct {
	rows        []*overviewPR
	machines    []Machine
	unavailable []Machine
	refreshing  bool
}

func (m *Module) overview(w http.ResponseWriter, r *http.Request) {
	list, err := m.readOverview(r.Context(), refreshRequested(r.URL.Query()))
	if err != nil {
		httpx.ServerError(w, "reading the pull request overview", err)
		return
	}
	unavailable := make([]string, 0, len(list.unavailable))
	for _, machine := range list.unavailable {
		unavailable = append(unavailable, machine.Name)
	}
	httpx.WriteJSON(w, map[string]any{"pullRequests": list.rows, "unavailableMachines": unavailable, "refreshing": list.refreshing})
}

// readOverview lists every unfinished linked PR across projects and machines
// from saved state, so a slow forge or owner never delays it. Outdated statuses
// and checks are then read in the background and announced by MetadataUpdated.
func (m *Module) readOverview(ctx context.Context, force bool) (overviewList, error) {
	var list overviewList
	links, err := m.readLinks(ctx, "")
	if err != nil {
		return list, fmt.Errorf("loading linked PRs: %w", err)
	}
	prs := map[string]*overviewPR{}
	for _, l := range links {
		addOverviewLink(prs, overviewLink{Link: l, local: true})
	}
	if m.d.Machines != nil && m.d.SidebarLinks != nil {
		if list.machines, err = m.d.Machines(ctx); err != nil {
			return list, fmt.Errorf("reading connected machines: %w", err)
		}
	}
	reachable, unavailable := m.addRemoteOverview(list.machines, prs)
	list.unavailable = unavailable
	now := m.now()
	rows := make([]*overviewPR, 0, len(prs))
	var local []Link
	for key, p := range prs {
		if p.PR.Status == "merged" {
			continue
		}
		p.PR = m.latestObserved(ctx, Link{Remote: p.Remote, Number: p.Number, PR: p.PR})
		if finished(p.PR) {
			continue
		}
		p.key, p.PR.Body = key, ""
		p.Checks = m.overviewState.checksFor(key, p.PR.HeadSHA)
		p.NextStep = nextStepOf(p.PR, p.Checks, now)
		rows = append(rows, p)
		for _, l := range p.links {
			if l.local {
				local = append(local, l.Link)
			}
		}
	}
	platformOf := m.platformLookup(ctx, local)
	for _, p := range rows {
		m.addOverviewSessions(ctx, p, reachable, platformOf)
	}
	sort.Slice(rows, func(i, j int) bool {
		if !rows[i].PR.UpdatedAt.Equal(rows[j].PR.UpdatedAt) {
			return rows[i].PR.UpdatedAt.After(rows[j].PR.UpdatedAt)
		}
		return rows[i].key < rows[j].key
	})
	list.rows = rows
	// Copy first: the refresh reads rows after the caller has used them.
	list.refreshing = m.startOverviewRefresh(append([]*overviewPR(nil), rows...), force)
	return list, nil
}

// nextStep groups unfinished PRs by what has to happen next. This is the only
// definition: the Pull requests page and the MCP overview both use it.
type nextStep string

const (
	stepNeeds   nextStep = "needs"
	stepReady   nextStep = "ready"
	stepWaiting nextStep = "waiting"
	stepStale   nextStep = "stale"
)

func nextStepOf(pr forge.PR, checks *overviewChecks, now time.Time) nextStep {
	switch {
	case now.Sub(pr.UpdatedAt) > overviewStaleAfter:
		return stepStale
	case pr.Mergeable != nil && !*pr.Mergeable, checks != nil && checks.State == forge.CIStateFailure:
		return stepNeeds
	case pr.Status == "open" && pr.Mergeable != nil && checks != nil && checks.State == forge.CIStateSuccess:
		return stepReady
	}
	return stepWaiting
}

// latestObserved returns the cached PR unless l's own copy is newer.
func (m *Module) latestObserved(ctx context.Context, l Link) forge.PR {
	if entry, ok := m.cachedPRStatus(ctx, l); ok && (entry.pr.Status == "merged" || !entry.pr.UpdatedAt.Before(l.PR.UpdatedAt)) {
		return entry.pr
	}
	return l.PR
}

func finished(pr forge.PR) bool { return pr.Status == "merged" || pr.Status == "closed" }

// addOverviewLink groups l with the other links to its PR. A merge confirmed by
// any owner is final; otherwise the newest copy describes the PR.
func addOverviewLink(prs map[string]*overviewPR, l overviewLink) {
	key := prStatusURL(l.Link)
	p := prs[key]
	if p == nil {
		p = &overviewPR{Remote: l.Remote, Number: l.Number, PR: l.PR}
		p.Remote.Name, p.Remote.URL = "", ""
		prs[key] = p
	} else if p.PR.Status != "merged" && (l.PR.Status == "merged" || l.PR.UpdatedAt.After(p.PR.UpdatedAt)) {
		p.PR = l.PR
	}
	p.links = append(p.links, l)
}

// addOverviewSessions fills p's sessions from its links. Reachable names the
// remote platforms that are connected now, and platformOf resolves a local link.
func (m *Module) addOverviewSessions(ctx context.Context, p *overviewPR, reachable map[string]bool, platformOf func(Link) (string, error)) {
	for _, l := range p.links {
		if l.local {
			platform, err := platformOf(l.Link)
			if err != nil {
				// List the PR anyway, with this session unreachable.
				log.WithError(err).WithField("session_id", l.SessionID).Warn("resolving a linked PR's platform")
				platform = ""
			}
			l.Platform = platform
			l.title = m.sessionTitle(ctx, l.Link)
			p.local = append(p.local, l.Link)
		}
		i := slices.IndexFunc(p.Sessions, func(s overviewSession) bool { return s.Platform == l.Platform && s.SessionID == l.SessionID })
		if i >= 0 {
			// A legacy hub row also present in its owner's snapshot.
			known := &p.Sessions[i]
			known.Title, known.RemoteName = cmp.Or(known.Title, l.title), cmp.Or(known.RemoteName, l.machine)
			continue
		}
		owner, _ := platforms.SplitPlatformID(l.Platform)
		p.Sessions = append(p.Sessions, overviewSession{Platform: l.Platform, SessionID: l.SessionID, Title: l.title, Directory: l.Directory,
			RemoteID: l.RemoteID, RemoteName: l.machine, Watching: l.Watching, Reachable: owner == "" && l.Platform != "" || reachable[l.Platform]})
	}
}

// sessionTitle names l's session by the execution its adapter knows. A remote
// owner's titles come from its snapshot, never from a live read.
func (m *Module) sessionTitle(ctx context.Context, l Link) string {
	t := m.deliveryTarget(ctx, l)
	if owner, _ := platforms.SplitPlatformID(t.Platform); owner != "" || m.d.SessionTitle == nil {
		return ""
	}
	return m.d.SessionTitle(ctx, t.Platform, t.SessionID)
}

// addRemoteOverview adds the hub's synced snapshots. It returns the connected
// remote platforms and the machines whose links could not be read.
func (m *Module) addRemoteOverview(machines []Machine, prs map[string]*overviewPR) (map[string]bool, []Machine) {
	reachable := map[string]bool{}
	var unavailable []Machine
	for _, machine := range machines {
		complete := len(machine.Platforms) > 0
		for _, platform := range machine.Platforms {
			reachable[platform] = true
			rows, status := m.d.SidebarLinks(platform)
			if status != platforms.PRSidebarReady {
				complete = false
				continue
			}
			for _, row := range rows {
				if row.Number <= 0 || !forge.ValidRepo(row.Remote.Repo) {
					continue
				}
				addOverviewLink(prs, overviewLink{title: row.Title, machine: machine.Name, sessionCreated: row.SessionCreatedAt, Link: Link{Platform: platform, SessionID: row.SessionID,
					Directory: row.Directory, RemoteID: machine.ID, Remote: row.Remote, Number: row.Number, PR: row.PR, Watching: row.Watching}})
			}
		}
		if !complete {
			unavailable = append(unavailable, machine)
		}
	}
	return reachable, unavailable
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
	return !ok || now.Sub(entry.checked()) >= age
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

// refreshOverviewHost reads one host's PR statuses in order, then the checks of
// their current heads. An unusable host still counts as read, so an open page
// does not retry it at once. Any worker can learn a rate limit meanwhile, so the
// pause is checked before every read.
func (m *Module) refreshOverviewHost(ctx context.Context, rows []*overviewPR, force bool) {
	f := m.statusForge(ctx, Link{Remote: rows[0].Remote, Number: rows[0].Number})
	stopped := func() bool { return ctx.Err() != nil || m.hostPaused(Link{Remote: rows[0].Remote}) }
	checksForge := f
	var due []*overviewPR
	usable := -1 // rows of due queued before the host failed; -1 while it works
	for _, p := range rows {
		if stopped() {
			return
		}
		now := m.now()
		pr := p.PR
		if m.overviewStatusDue(ctx, p, now, force) {
			if f != nil {
				read, checked, err := m.lookupStatus(ctx, Link{Remote: p.Remote, Number: p.Number, PR: p.PR})
				if errors.Is(err, errHostPaused) {
					return
				}
				if err == nil {
					pr = read
					m.saveStatus(ctx, m.ownedHere(ctx, p.local), pr, checked)
				} else if m.overviewHostFailed(p, err) {
					f, usable = nil, len(due)
				}
			}
			m.overviewState.mu.Lock()
			m.overviewState.status[p.key] = now
			m.overviewState.mu.Unlock()
		}
		current := &overviewPR{key: p.key, Remote: p.Remote, PR: pr}
		if !finished(pr) && m.overviewState.checksDue(current, now, force) {
			due = append(due, current)
		}
	}
	if usable < 0 {
		usable = len(due)
	}
	// Heads read before the host failed still get their checks.
	for _, part := range []struct {
		f    forge.Forge
		rows []*overviewPR
	}{{checksForge, due[:usable]}, {nil, due[usable:]}} {
		if len(part.rows) > 0 && !stopped() {
			m.refreshOverviewChecks(ctx, part.f, part.rows, stopped)
		}
	}
}

// refreshOverviewChecks reads the check summaries of rows on one host, in one
// request where the forge can. A nil forge marks them as read without a result.
func (m *Module) refreshOverviewChecks(ctx context.Context, f forge.Forge, rows []*overviewPR, stopped func() bool) {
	if batch, ok := f.(forge.CheckSummarizer); ok {
		commits := make([]forge.Commit, 0, len(rows))
		for _, p := range rows {
			commits = append(commits, forge.Commit{Repo: p.Remote.Repo, SHA: p.PR.HeadSHA})
		}
		now := m.now()
		summaries, err := readSummaries(ctx, batch, commits)
		if err != nil {
			m.overviewHostFailed(rows[0], err)
		}
		for i, p := range rows {
			var checks *overviewChecks
			if summary, ok := summaries[commits[i]]; ok {
				checks = &summary
			}
			m.overviewState.saveChecks(p.key, p.PR.HeadSHA, checks, now)
		}
		return
	}
	for _, p := range rows {
		if stopped() {
			return
		}
		now := m.now()
		var checks *overviewChecks
		if f != nil {
			read, err := readOverviewChecks(ctx, f, p.Remote.Repo, p.PR.HeadSHA)
			if err != nil && m.overviewHostFailed(p, err) {
				f = nil
			}
			checks = read
		}
		m.overviewState.saveChecks(p.key, p.PR.HeadSHA, checks, now)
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

func readSummaries(ctx context.Context, f forge.CheckSummarizer, commits []forge.Commit) (map[forge.Commit]forge.CheckSummary, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	summaries, _, err := f.CheckSummaries(ctx, commits)
	return summaries, err
}

func readOverviewChecks(ctx context.Context, f forge.Forge, repo, sha string) (*overviewChecks, error) {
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
	summary := forge.Summarize(ci.Checks)
	summary.State = ci.State
	return &summary, nil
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
