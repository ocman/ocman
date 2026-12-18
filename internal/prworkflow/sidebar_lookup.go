package prworkflow

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"sync"
	"time"

	"github.com/ocman/ocman/internal/forge"
	"github.com/ocman/ocman/internal/module"
)

const (
	// sidebarMetadataTTL is how long a sidebar read is served without asking the forge.
	sidebarMetadataTTL = time.Minute
	// sidebarLookupTimeout bounds the background lookup itself.
	sidebarLookupTimeout = 30 * time.Second
)

// sidebarMetadataWait bounds how long one sidebar request waits for the
// forge. Past it the request answers with last-known data flagged stale and
// the lookup finishes in the background. A var for tests.
var sidebarMetadataWait = 5 * time.Second

// sidebarLookups shares one forge lookup per PR across sidebar requests and
// remembers the last result, so hovering never fans out into forge calls.
type sidebarLookups struct {
	workers module.Workers
	mu      sync.Mutex
	entries map[string]sidebarEntry
	calls   map[string]*sidebarCall
}

type sidebarEntry struct {
	pr forge.PR
	at time.Time
}

type sidebarCall struct {
	done     chan struct{}
	finished bool
	pr       forge.PR
	err      error
	// late holds links whose request gave up waiting; they are told by event.
	late []Link
}

func newSidebarLookups() *sidebarLookups {
	return &sidebarLookups{entries: map[string]sidebarEntry{}, calls: map[string]*sidebarCall{}}
}

func sidebarKey(l Link) string {
	return fmt.Sprintf("%s\x00%s\x00%d", l.Remote.Host, l.Remote.Repo, l.Number)
}

// lookup returns the PR for l. stale reports that pr is last-known data and
// that a background refresh will publish the result through updated.
func (s *sidebarLookups) lookup(ctx context.Context, wait <-chan struct{}, f forge.Forge, l Link, now time.Time, force bool, prep func(context.Context) context.Context, updated func([]Link)) (pr forge.PR, stale bool, err error) {
	key := sidebarKey(l)
	s.mu.Lock()
	entry, cached := s.entries[key]
	if cached && !force && now.Sub(entry.at) < sidebarMetadataTTL {
		s.mu.Unlock()
		return entry.pr, false, nil
	}
	call := s.calls[key]
	if call == nil {
		call = &sidebarCall{done: make(chan struct{})}
		s.calls[key] = call
		if !s.workers.Go(func(life context.Context) { s.run(prep(life), key, call, f, l, now, updated) }) {
			delete(s.calls, key)
			s.mu.Unlock()
			return forge.PR{}, false, context.Canceled
		}
	}
	s.mu.Unlock()

	select {
	case <-call.done:
		return call.pr, false, call.err
	case <-wait:
	case <-ctx.Done():
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if call.finished {
		return call.pr, false, call.err
	}
	call.late = append(call.late, l)
	if cached {
		return entry.pr, true, nil
	}
	return l.PR, true, nil
}

func (s *sidebarLookups) run(ctx context.Context, key string, call *sidebarCall, f forge.Forge, l Link, at time.Time, updated func([]Link)) {
	ctx, cancel := context.WithTimeout(ctx, sidebarLookupTimeout)
	defer cancel()
	pr, err := f.LookupPR(ctx, l.Remote.Repo, l.Number)
	s.mu.Lock()
	call.pr, call.err, call.finished = pr, err, true
	if err == nil {
		s.entries[key] = sidebarEntry{pr: pr, at: at}
	}
	delete(s.calls, key)
	late := call.late
	s.mu.Unlock()
	close(call.done)
	if err != nil || updated == nil || len(late) == 0 {
		return
	}
	for i := range late {
		late[i].applyMetadata(pr)
	}
	updated(late)
}

// sidebarMetadata fills links for a sidebar read. It never makes a request
// wait longer than sidebarMetadataWait: a lookup still running then is
// answered with last-known data flagged Stale, and finishes in the background,
// where MetadataUpdated publishes the result.
func (m *Module) sidebarMetadata(ctx context.Context, q url.Values, links []Link) {
	waited := make(chan struct{})
	timer := time.AfterFunc(sidebarMetadataWait, func() { close(waited) })
	defer timer.Stop()
	force := q.Get("revalidate") == "true"
	prep := func(c context.Context) context.Context { return prMetadataContext(c, q, false) }
	now := time.Now()
	if m.d.Now != nil {
		now = m.d.Now()
	}
	var wg sync.WaitGroup
	for i := range links {
		l := &links[i]
		f, ok := m.d.ResolveForge(l.Remote)
		if !ok || l.Number <= 0 || !forge.ValidRepo(l.Remote.Repo) {
			l.markMetadataUnavailable()
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			pr, stale, err := m.sidebar.lookup(ctx, waited, f, *l, now, force, prep, m.d.MetadataUpdated)
			if err != nil {
				l.markMetadataUnavailable()
				return
			}
			l.applyMetadata(pr)
			l.Stale = stale
			l.MetadataUnavailable = false
			if l.LastError == metadataUnavailableMessage {
				l.LastError = ""
			}
		}()
	}
	wg.Wait()
}

// UpdateNotice is the payload of the event that follows a stale sidebar read.
// The global event stream is open to any signed-in client, while the sidebar
// route is local-only, so the notice names only the PRs that changed: clients
// re-read the data through the guarded route.
func UpdateNotice(links []Link) ([]byte, error) {
	type notice struct {
		Host   string `json:"host"`
		Repo   string `json:"repo"`
		Number int    `json:"number"`
	}
	changed := make([]notice, 0, len(links))
	for _, l := range links {
		changed = append(changed, notice{Host: l.Remote.Host, Repo: l.Remote.Repo, Number: l.Number})
	}
	return json.Marshal(map[string]any{"pullRequests": changed})
}
