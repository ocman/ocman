package prworkflow

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"sort"
	"time"

	"github.com/ocman/ocman/internal/forge"
	"github.com/ocman/ocman/internal/forge/forgehttp"
	log "github.com/sirupsen/logrus"
)

const (
	statusRefreshInterval = 2 * time.Minute
	// statusRefreshAge is how old an unfinished PR's status may get.
	statusRefreshAge = 30 * time.Minute
	// statusRefreshBatch caps forge lookups per run, so a large backlog is
	// spread over several runs instead of sent at once.
	statusRefreshBatch = 20
	statusRetryMax     = 24 * time.Hour
)

type statusRetry struct {
	failures int
	at       time.Time
}

// statusGroup is one PR with every unwatched link to it.
type statusGroup struct {
	key     string
	links   []Link
	checked time.Time
}

// refreshStatuses keeps the saved status of unfinished, unwatched PRs current.
// Without it a PR merged on the forge stays saved as open until someone opens
// its session. Watches read their own PRs.
func (m *Module) refreshStatuses(ctx context.Context) {
	if m.d.ResolveForge == nil {
		return
	}
	links, err := m.readLinks(ctx, "")
	if err != nil {
		if ctx.Err() == nil {
			log.WithError(err).Warn("read linked PRs for status refresh")
		}
		return
	}
	hosts := map[string]forge.Forge{} // nil: skip the host for this run
	lookups := 0
	for _, g := range m.dueStatuses(ctx, links) {
		if ctx.Err() != nil || lookups >= statusRefreshBatch {
			return
		}
		l := g.links[0]
		host := watchHost(l)
		f, seen := hosts[host]
		if !seen {
			f = m.statusForge(ctx, l)
			hosts[host] = f
		}
		if f == nil {
			continue
		}
		lookups++
		pr, checked, err := m.lookupStatus(ctx, l)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			if errors.Is(err, errHostPaused) || m.statusFailed(g.key, host, err) {
				hosts[host] = nil
			}
			continue
		}
		delete(m.statusRetry, g.key)
		m.saveStatus(ctx, g.links, pr, checked)
	}
}

func (m *Module) lookupStatus(ctx context.Context, l Link) (forge.PR, time.Time, error) {
	// Read live rather than through the shared GitHub cache: revalidating its
	// entries would use up the hourly allowance the dashboard depends on.
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	return m.lookupAdmittedPR(ctx, l, true, func() error {
		if m.hostPaused(l) {
			return errHostPaused
		}
		return nil
	})
}

// errHostPaused means a read was skipped, not attempted.
var errHostPaused = errors.New("forge host is paused by a rate limit")

func (m *Module) hostPaused(l Link) bool { return m.pausedUntil(watchHost(l)).After(m.now()) }

// dueStatuses groups links by PR and returns the PRs that need a forge read,
// longest unchecked first. A status observed elsewhere is saved right away.
func (m *Module) dueStatuses(ctx context.Context, links []Link) []*statusGroup {
	groups := map[string]*statusGroup{}
	var candidates []Link
	for _, l := range links {
		if l.Watching || (l.PR.Status != "open" && l.PR.Status != "draft") || l.Number <= 0 || !forge.ValidRepo(l.Remote.Repo) {
			continue
		}
		key := prStatusURL(l)
		if groups[key] == nil {
			groups[key] = &statusGroup{key: key}
		}
		groups[key].links = append(groups[key].links, l)
		candidates = append(candidates, l)
	}
	platformOf := m.platformLookup(ctx, candidates)
	due := make([]*statusGroup, 0, len(groups))
	now := m.now()
	for _, g := range groups {
		if g.links = m.ownedLinks(g.links, platformOf); len(g.links) == 0 {
			continue
		}
		if entry, ok := m.cachedPRStatus(ctx, g.links[0]); ok {
			g.checked = entry.checked()
			if entry.pr.Status == "merged" || now.Sub(g.checked) < statusRefreshAge {
				// These links were just read, so skip the ones that are current.
				outdated := slices.DeleteFunc(g.links, func(l Link) bool { return samePR(l.PR, withBody(entry.pr, l)) })
				m.saveStatus(ctx, outdated, entry.pr, g.checked)
				continue
			}
		}
		// Only forge reads back off; what others observed is saved above.
		if m.statusRetry[g.key].at.After(now) {
			continue
		}
		due = append(due, g)
	}
	sort.Slice(due, func(i, j int) bool {
		if !due[i].checked.Equal(due[j].checked) {
			return due[i].checked.Before(due[j].checked)
		}
		return due[i].key < due[j].key
	})
	return due
}

// ownedHere drops legacy hub rows of remote sessions; their owner refreshes
// them once the watch sweep has handed them over.
func (m *Module) ownedHere(ctx context.Context, links []Link) []Link {
	return m.ownedLinks(links, m.platformLookup(ctx, links))
}

// ownedLinks is ownedHere with platforms resolved by platformOf.
func (m *Module) ownedLinks(links []Link, platformOf func(Link) (string, error)) []Link {
	owned := links[:0]
	for _, l := range links {
		platform, err := platformOf(l)
		if err != nil {
			log.WithError(err).WithField("session_id", l.SessionID).Warn("resolving a linked PR's platform")
			continue // The next run retries.
		}
		l.Platform = platform
		if owner, err := m.remote(targetOf(l)); err == nil && owner == nil {
			owned = append(owned, l)
		}
	}
	return owned
}

// statusForge returns nil when l's host should not be polled now. Anonymous
// reads are skipped because their small quota is shared with the dashboard.
func (m *Module) statusForge(ctx context.Context, l Link) forge.Forge {
	f, ok := m.d.ResolveForge(l.Remote)
	if !ok || m.hostPaused(l) {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if _, err := f.CurrentUser(ctx); err != nil {
		if errors.Is(err, forge.ErrRateLimited) {
			m.pauseHost(watchHost(l), err)
		}
		return nil
	}
	return f
}

// statusFailed schedules a PR's retry and reports whether to leave its host
// alone for the rest of this run.
func (m *Module) statusFailed(key, host string, err error) bool {
	if isRateLimited(err) {
		m.pauseHost(host, err)
		return true
	}
	retry := m.statusRetry[key]
	retry.failures++
	retry.at = m.now().Add(min(statusRefreshAge<<min(retry.failures, 6), statusRetryMax))
	m.statusRetry[key] = retry
	// A deleted PR or repository says nothing about the host's other PRs.
	return !isNotFound(err)
}

func isRateLimited(err error) bool { return errors.Is(err, forge.ErrRateLimited) }

func isNotFound(err error) bool {
	var response *forgehttp.ResponseError
	return errors.As(err, &response) && response.Status == http.StatusNotFound
}

func (m *Module) pauseHost(host string, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.pauseHostLocked(host, err)
}

// pauseHostLocked records a rate limit and returns when reads may resume.
// Caller holds m.mu.
func (m *Module) pauseHostLocked(host string, err error) time.Time {
	until := m.now().Add(2 * time.Minute)
	var response *forgehttp.ResponseError
	if errors.As(err, &response) && response.RateLimit.ResetAt.After(until) {
		until = response.RateLimit.ResetAt
	}
	// Another read of this host may have learned a later deadline.
	if paused := m.paused[host]; paused.After(until) {
		until = paused
	}
	m.paused[host] = until
	return until
}

// saveStatus stores pr with each link as it is by now. A watch started or a
// newer status saved during the lookup wins. checked is when pr was observed.
func (m *Module) saveStatus(ctx context.Context, links []Link, pr forge.PR, checked time.Time) {
	if len(links) == 0 {
		return
	}
	// Record the observation first, also when it changes no link: a lookup skips
	// its cache write while the writer is busy, and without a record a late older
	// observation could not be told apart.
	if err := m.recordObservation(ctx, links[0], pr, checked); err != nil {
		logStatusSave(ctx, links[0], err)
		return
	}
	for _, l := range links {
		m.saveLinkStatus(ctx, l, pr, checked)
	}
}

// recordObservation puts pr in the status cache unless it holds this or a later
// observation already. updateStatus then compares against it.
func (m *Module) recordObservation(ctx context.Context, l Link, pr forge.PR, checked time.Time) error {
	if entry, ok := m.cachedPRStatus(ctx, l); ok && (!entry.next.Valid || entry.next.Int64 >= checked.Add(sidebarMetadataTTL).UnixMilli()) {
		return nil
	}
	_, err := savePRStatus(ctx, m.d.DB.SQL(), l, pr, checked)
	return err
}

// withBody keeps l's description, which the status cache omits.
func withBody(pr forge.PR, l Link) forge.PR {
	pr.Body = cmp.Or(pr.Body, l.PR.Body)
	return pr
}

// samePR compares the stored form; equal times can differ in memory by zone.
func samePR(a, b forge.PR) bool {
	a.UpdatedAt, b.UpdatedAt = a.UpdatedAt.UTC(), b.UpdatedAt.UTC()
	a.CreatedAt, b.CreatedAt = a.CreatedAt.UTC(), b.CreatedAt.UTC()
	left, errLeft := json.Marshal(a)
	right, errRight := json.Marshal(b)
	return errLeft == nil && errRight == nil && bytes.Equal(left, right)
}

func (m *Module) saveLinkStatus(ctx context.Context, l Link, pr forge.PR, checked time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	stored, err := m.storedLink(ctx, l)
	if err != nil {
		logStatusSave(ctx, l, err)
		return
	}
	if stored.Watching || stored.PR.Status == "merged" {
		return
	}
	if pr.Status != "merged" && pr.UpdatedAt.Before(stored.PR.UpdatedAt) {
		return
	}
	// Compare with the stored row, not l: another worker may have saved an older
	// reading since l was loaded.
	if pr = withBody(pr, stored); samePR(stored.PR, pr) {
		return
	}
	stored.PR = pr
	// A failed write is retried from the status cache on the next run.
	logStatusSave(ctx, l, m.updateStatus(ctx, stored, checked))
}

// logStatusSave stays quiet when the link was removed or a newer observation
// won: both are ordinary races.
func logStatusSave(ctx context.Context, l Link, err error) {
	if err != nil && ctx.Err() == nil && !errors.Is(err, errLinkGone) {
		log.WithError(err).WithFields(log.Fields{"platform": l.Platform, "session_id": l.SessionID, "url": prStatusURL(l)}).Warn("save refreshed PR status")
	}
}
