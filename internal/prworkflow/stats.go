package prworkflow

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/ocman/ocman/internal/forge"
	"github.com/ocman/ocman/internal/httpx"
	"github.com/ocman/ocman/internal/state"
)

// statsDay counts the linked PRs placed on one local day (see statsDate) by
// their current status, with the lines they change.
type statsDay struct {
	Date      string `json:"date"`
	Open      int    `json:"open"`
	Draft     int    `json:"draft"`
	Merged    int    `json:"merged"`
	Closed    int    `json:"closed"`
	Additions int    `json:"additions"`
	Deletions int    `json:"deletions"`
}

func (d *statsDay) add(pr forge.PR) {
	switch pr.Status {
	case "draft":
		d.Draft++
	case "merged":
		d.Merged++
	case "closed":
		d.Closed++
	default:
		d.Open++
	}
	if pr.Additions != nil && pr.Deletions != nil {
		d.Additions += *pr.Additions
		d.Deletions += *pr.Deletions
	}
}

type prStats struct {
	Daily []statsDay `json:"daily"`
	// Undated PRs are in no day: their creation date is unknown.
	Undated int `json:"undated"`
	// Unsized PRs are counted without their changed lines.
	Unsized int `json:"unsized"`
	// UnavailableMachines is a count because a machine's name can be its address.
	UnavailableMachines int `json:"unavailableMachines"`
}

// statsWindow is a range of local dates, both inclusive. An empty from starts
// at the first PR.
type statsWindow struct{ from, to string }

var errStatsWindow = errors.New("from and to must be dates since 1970, in order")

func parseStatsWindow(q url.Values, now time.Time) (statsWindow, error) {
	today := now.In(time.Local).Format(time.DateOnly)
	from, to := q.Get("from"), q.Get("to")
	if from == "" && to == "" {
		return statsWindow{to: today}, nil
	}
	_, errFrom := time.Parse(time.DateOnly, from)
	_, errTo := time.Parse(time.DateOnly, to)
	// ISO dates sort as text.
	if errFrom != nil || errTo != nil || from < "1970-01-01" || to < from {
		return statsWindow{}, errStatsWindow
	}
	return statsWindow{from: from, to: min(to, today)}, nil
}

func (m *Module) stats(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	window, err := parseStatsWindow(q, m.now())
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	dir := strings.TrimSpace(q.Get("dir"))
	if len(dir) > 1 {
		dir = strings.TrimSuffix(dir, "/")
	}
	result, err := m.readStats(r.Context(), window, dir)
	if err != nil {
		httpx.ServerError(w, "reading pull request stats", err)
		return
	}
	httpx.WriteJSON(w, result)
}

// readStats counts every linked PR once, from saved links and remote snapshots
// only. A PR is in scope when any of its sessions belongs to dir.
func (m *Module) readStats(ctx context.Context, window statsWindow, dir string) (prStats, error) {
	var result prStats
	links, err := m.readLinks(ctx, "")
	if err != nil {
		return result, fmt.Errorf("loading linked PRs: %w", err)
	}
	created, err := m.sessionsCreated(ctx, links)
	if err != nil {
		return result, err
	}
	prs := map[string]*overviewPR{}
	for _, l := range links {
		addOverviewLink(prs, overviewLink{Link: l, local: true, sessionCreated: created[l.SessionID]})
	}
	if m.d.Machines != nil && m.d.SidebarLinks != nil {
		machines, err := m.d.Machines(ctx)
		if err != nil {
			return result, fmt.Errorf("reading connected machines: %w", err)
		}
		_, unavailable := m.addRemoteOverview(machines, prs)
		result.UnavailableMachines = len(unavailable)
	}
	days := map[string]*statsDay{}
	first := window.from
	for _, p := range prs {
		if !p.inDirectory(dir) {
			continue
		}
		pr := m.statsPR(ctx, p)
		if pr.CreatedAt.IsZero() {
			result.Undated++
			continue
		}
		date := p.statsDate(pr.CreatedAt).In(time.Local).Format(time.DateOnly)
		if date < window.from || date > window.to {
			continue
		}
		if first == "" || date < first {
			first = date
		}
		if days[date] == nil {
			days[date] = &statsDay{}
		}
		days[date].add(pr)
		if missingStats(pr) {
			result.Unsized++
		}
	}
	result.Daily = fillDays(days, first, window.to)
	return result, nil
}

// statsPR is the latest known state of p. Copies saved by an older version
// lack the creation date and size, so those can come from any copy.
func (m *Module) statsPR(ctx context.Context, p *overviewPR) forge.PR {
	pr := p.PR
	if pr.Status != "merged" { // a merge is final, but a closed PR can be reopened
		pr = m.latestObserved(ctx, Link{Remote: p.Remote, Number: p.Number, PR: pr})
	}
	for _, l := range p.links {
		if pr.CreatedAt.IsZero() {
			pr.CreatedAt = l.PR.CreatedAt
		}
		pr.Additions = cmp.Or(pr.Additions, l.PR.Additions)
		pr.Deletions = cmp.Or(pr.Deletions, l.PR.Deletions)
	}
	return pr
}

// statsDate places a PR on the day it was created, or on the day its earliest
// session started when that is later. The day it was linked is not used, so
// linking past PRs in bulk does not move them all to one day.
func (p *overviewPR) statsDate(created time.Time) time.Time {
	var session time.Time
	for _, l := range p.links {
		if !l.sessionCreated.IsZero() && (session.IsZero() || l.sessionCreated.Before(session)) {
			session = l.sessionCreated
		}
	}
	if session.After(created) {
		return session
	}
	return created
}

// sessionsCreated reads when the sessions of links started, by session ID.
func (m *Module) sessionsCreated(ctx context.Context, links []Link) (map[string]time.Time, error) {
	if m.d.SessionsCreated == nil || len(links) == 0 {
		return nil, nil
	}
	ids := make([]string, len(links))
	for i, l := range links {
		ids[i] = l.SessionID
	}
	created, err := m.d.SessionsCreated(ctx, ids)
	if err != nil {
		return nil, fmt.Errorf("reading session dates: %w", err)
	}
	return created, nil
}

// inDirectory reports whether a session of p runs in dir. Managed worktrees live
// beside their project, so a worktree session also counts toward its project.
func (p *overviewPR) inDirectory(dir string) bool {
	return dir == "" || slices.ContainsFunc(p.links, func(l overviewLink) bool {
		return withinDirectory(l.Directory, dir) || withinDirectory(state.ProjectRootForDirectory(l.Directory), dir)
	})
}

func withinDirectory(path, dir string) bool {
	return path == dir || strings.HasPrefix(path, strings.TrimSuffix(dir, "/")+"/")
}

// fillDays lists every day from first to last, including those without PRs.
func fillDays(days map[string]*statsDay, first, last string) []statsDay {
	filled := []statsDay{}
	// Stepping in UTC keeps every day 24 hours long.
	day, err := time.Parse(time.DateOnly, first)
	if err != nil {
		return filled // all time without any PR
	}
	for ; day.Format(time.DateOnly) <= last; day = day.AddDate(0, 0, 1) {
		date := day.Format(time.DateOnly)
		row := statsDay{}
		if days[date] != nil {
			row = *days[date]
		}
		row.Date = date
		filled = append(filled, row)
	}
	return filled
}
