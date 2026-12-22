package prworkflow

import (
	"context"
	"net/url"
	"sync"
	"time"

	"github.com/ocman/ocman/internal/forge"
	"github.com/ocman/ocman/internal/module"
)

// sidebarLookupTimeout bounds the background lookup itself.
const sidebarLookupTimeout = 30 * time.Second

// sidebarMetadataWait bounds how long one sidebar request waits for the
// forge. Past it the request answers with last-known data flagged stale and
// the lookup finishes in the background. A var for tests.
var sidebarMetadataWait = 5 * time.Second

// sidebarLookups shares one in-flight lookup per PR across sidebar requests.
type sidebarLookups struct {
	workers module.Workers
	mu      sync.Mutex
	calls   map[string]*sidebarCall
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
	return &sidebarLookups{calls: map[string]*sidebarCall{}}
}

// lookup returns the PR for l. stale reports that pr is last-known data and
// that a background refresh will publish the result through updated.
func (s *sidebarLookups) lookup(ctx context.Context, wait <-chan struct{}, l Link, fallback forge.PR, lookup func(context.Context) (forge.PR, error), updated func([]Link)) (pr forge.PR, stale bool, err error) {
	key := prStatusURL(l)
	s.mu.Lock()
	call := s.calls[key]
	if call == nil {
		call = &sidebarCall{done: make(chan struct{})}
		s.calls[key] = call
		if !s.workers.Go(func(life context.Context) { s.run(life, key, call, lookup, updated) }) {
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
	return fallback, true, nil
}

func (s *sidebarLookups) run(ctx context.Context, key string, call *sidebarCall, lookup func(context.Context) (forge.PR, error), updated func([]Link)) {
	ctx, cancel := context.WithTimeout(ctx, sidebarLookupTimeout)
	defer cancel()
	pr, err := lookup(ctx)
	s.mu.Lock()
	call.pr, call.err, call.finished = pr, err, true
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
	var wg sync.WaitGroup
	for i := range links {
		l := &links[i]
		if l.PR.Status == "merged" {
			continue
		}
		f, ok := m.d.ResolveForge(l.Remote)
		if !ok || l.Number <= 0 || !forge.ValidRepo(l.Remote.Repo) {
			l.markMetadataUnavailable()
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			fallback := l.PR
			if entry, ok := m.cachedPRStatus(ctx, *l); ok {
				if entry.fresh(m.now(), force) {
					l.applyMetadata(entry.pr)
					l.Stale, l.MetadataUnavailable = false, false
					return
				}
				fallback = entry.pr
			}
			link := *l // the worker may outlive this request and its mutable row
			pr, stale, err := m.sidebar.lookup(ctx, waited, link, fallback, func(c context.Context) (forge.PR, error) {
				return m.lookupPRMetadata(prMetadataContext(c, q, false), f, link, force)
			}, m.d.MetadataUpdated)
			if err != nil {
				l.markMetadataUnavailable()
				return
			}
			l.applyMetadata(pr)
			l.Stale = stale
			l.MetadataUnavailable = false
		}()
	}
	wg.Wait()
}
