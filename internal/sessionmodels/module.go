// Package sessionmodels caches each session's model picker catalog.
//
// Reading a platform's model catalog can take seconds (it asks the running
// agent server or a remote machine), and the picker waited for it every
// time. The cache answers with the last list it read at once. A list older
// than MaxAge is still answered, and a background read replaces it; when the
// replacement differs, Changed tells clients to read again.
package sessionmodels

import (
	"context"
	"maps"
	"reflect"
	"slices"
	"sync"
	"time"

	log "github.com/sirupsen/logrus"

	"github.com/ocman/ocman/internal/module"
	"github.com/ocman/ocman/internal/platforms"
)

const (
	// DefaultMaxAge is how long a list is served before a background read
	// replaces it.
	DefaultMaxAge = 5 * time.Minute
	// DefaultMaxEntries bounds how many sessions' lists are kept; the least
	// recently read is evicted first.
	DefaultMaxEntries = 256
	// refreshTimeout bounds one background read.
	refreshTimeout = 30 * time.Second
)

// Fetch reads a session's catalog from its platform.
type Fetch func(context.Context) (*platforms.SessionModelsResponse, error)

type Deps struct {
	// MaxAge defaults to DefaultMaxAge.
	MaxAge time.Duration
	// MaxEntries defaults to DefaultMaxEntries.
	MaxEntries int
	// Now defaults to time.Now.
	Now func() time.Time
	// Changed reports a background read that replaced a session's list with
	// a different one. Nil skips the notification.
	Changed func(platform, sessionID string)
}

// Module holds the cache and runs its background reads under the server
// lifetime. It mounts no routes; the session models route reads through Get.
type Module struct {
	d       Deps
	workers module.Workers

	mu      sync.Mutex
	gen     uint64 // bumped by Reset; reads started earlier are not stored
	entries map[key]*entry
}

type key struct{ platform, sessionID string }

type entry struct {
	resp       *platforms.SessionModelsResponse
	fetched    time.Time
	used       time.Time // last read, for eviction
	refreshing bool
}

var (
	_ module.Module = (*Module)(nil)
	_ module.Runner = (*Module)(nil)
)

func New(d Deps) *Module {
	if d.MaxAge <= 0 {
		d.MaxAge = DefaultMaxAge
	}
	if d.MaxEntries <= 0 {
		d.MaxEntries = DefaultMaxEntries
	}
	if d.Now == nil {
		d.Now = time.Now
	}
	return &Module{d: d, entries: map[key]*entry{}}
}

func (*Module) Name() string         { return "session-models" }
func (*Module) Routes(module.Router) {}
func (m *Module) Run(ctx context.Context) {
	m.workers.Bind(ctx)
	defer m.workers.Close()
	<-ctx.Done()
}

// Get returns the session's cached list, starting a background read when it
// is older than MaxAge. Without a cached list it reads synchronously and
// caches a successful result. The caller owns the returned copy.
func (m *Module) Get(ctx context.Context, platform, sessionID string, fetch Fetch) (*platforms.SessionModelsResponse, error) {
	k := key{platform, sessionID}
	m.mu.Lock()
	if e := m.entries[k]; e != nil {
		now := m.d.Now()
		e.used = now
		resp := clone(e.resp)
		if !e.refreshing && now.Sub(e.fetched) >= m.d.MaxAge {
			e.refreshing = true
			m.refresh(k, e, m.gen, fetch)
		}
		m.mu.Unlock()
		return resp, nil
	}
	m.mu.Unlock()
	return m.Refresh(ctx, platform, sessionID, fetch)
}

// Refresh reads the session's list from its platform now and caches it,
// for an explicit reload. Background reads started earlier cannot replace
// the result. A failed read drops the cached list.
func (m *Module) Refresh(ctx context.Context, platform, sessionID string, fetch Fetch) (*platforms.SessionModelsResponse, error) {
	k := key{platform, sessionID}
	m.mu.Lock()
	gen := m.gen
	m.mu.Unlock()

	resp, err := fetch(ctx)
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.gen != gen {
		// Reset ran during the read: answer, but do not cache an older view.
		if err != nil || resp == nil {
			return resp, err
		}
		return clone(resp), nil
	}
	if err != nil || resp == nil {
		delete(m.entries, k)
		return resp, err
	}
	m.store(k, resp)
	return clone(resp), nil
}

// store replaces k's entry, evicting the least recently read list past
// MaxEntries. Replacing the entry fences any refresh still running for the
// old one. Called with m.mu held.
func (m *Module) store(k key, resp *platforms.SessionModelsResponse) {
	now := m.d.Now()
	m.entries[k] = &entry{resp: resp, fetched: now, used: now}
	for len(m.entries) > m.d.MaxEntries {
		var oldest key
		var oldestUsed time.Time
		first := true
		for ek, e := range m.entries {
			if ek != k && (first || e.used.Before(oldestUsed)) {
				oldest, oldestUsed, first = ek, e.used, false
			}
		}
		delete(m.entries, oldest)
	}
}

// Reset forgets every cached list, so the next read of each session goes to
// its platform. Use it when shared inputs such as favorites change.
func (m *Module) Reset() {
	m.mu.Lock()
	m.gen++
	m.entries = map[key]*entry{}
	m.mu.Unlock()
}

// refresh replaces e in the background. Called with m.mu held.
func (m *Module) refresh(k key, e *entry, gen uint64, fetch Fetch) {
	started := m.workers.Go(func(ctx context.Context) {
		module.RunWithRecover("session models refresh", func() {
			ctx, cancel := context.WithTimeout(ctx, refreshTimeout)
			defer cancel()
			resp, err := fetch(ctx)
			m.finishRefresh(k, e, gen, resp, err)
		})
	})
	if !started {
		e.refreshing = false
	}
}

func (m *Module) finishRefresh(k key, e *entry, gen uint64, resp *platforms.SessionModelsResponse, err error) {
	m.mu.Lock()
	if m.gen != gen || m.entries[k] != e {
		m.mu.Unlock()
		return
	}
	e.refreshing = false
	if err != nil || resp == nil {
		// Never keep serving a list the platform no longer answers for, such
		// as a disconnected remote's: the next read asks again and fails
		// visibly.
		delete(m.entries, k)
		m.mu.Unlock()
		if err != nil {
			log.WithError(err).WithFields(log.Fields{"platform": k.platform, "session_id": k.sessionID}).
				Debug("refreshing cached session models")
		}
		return
	}
	changed := !reflect.DeepEqual(e.resp, resp)
	m.store(k, resp)
	m.entries[k].used = e.used
	m.mu.Unlock()
	if changed && m.d.Changed != nil {
		m.d.Changed(k.platform, k.sessionID)
	}
}

// clone copies the parts callers may modify: the model slice and defaults map.
func clone(resp *platforms.SessionModelsResponse) *platforms.SessionModelsResponse {
	out := *resp
	out.Models = slices.Clone(resp.Models)
	out.ProviderDefaults = maps.Clone(resp.ProviderDefaults)
	return &out
}
