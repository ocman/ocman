// Package sessionmodels caches the model lists that model pickers show.
//
// Reading a platform's model catalog can take seconds (it asks the running
// agent server, a CLI or a remote machine). The cache answers with the last
// list it read at once. A list older than MaxAge is still answered, and a
// background read replaces it; when the replacement differs, Changed tells
// clients to read again.
//
// Lists differ per session and directory, so memory keeps them apart. The
// database keeps only the last complete list of each platform account. A
// session or directory not read before borrows that list while its own is read.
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
	"github.com/ocman/ocman/internal/state"
)

const (
	// DefaultMaxAge is how long a list is served before a background read
	// replaces it.
	DefaultMaxAge = 5 * time.Minute
	// DefaultMaxEntries bounds how many lists are kept in memory; the least
	// recently read is evicted first.
	DefaultMaxEntries = 256
	// refreshTimeout bounds one background read.
	refreshTimeout = 30 * time.Second
	// retryDelay is how long a failed background read is not repeated.
	retryDelay = 30 * time.Second
	// storeTimeout bounds one database access.
	storeTimeout = 5 * time.Second
)

// Fetch reads a catalog from its platform.
type Fetch func(context.Context) (*platforms.SessionModelsResponse, error)

// Key names what a list was read for. Platform is the registration key, which
// keeps accounts and machines apart. SessionID is empty for a directory's list.
type Key struct{ Platform, SessionID, Directory string }

type Deps struct {
	// DB keeps each platform's last list across restarts. Nil keeps lists in
	// memory only.
	DB *state.DB
	// MaxAge defaults to DefaultMaxAge.
	MaxAge time.Duration
	// MaxEntries defaults to DefaultMaxEntries.
	MaxEntries int
	// Now defaults to time.Now.
	Now func() time.Time
	// Changed reports that a list Get has answered with was replaced by a
	// different one. Nil skips the notification.
	Changed func(Key)
}

// Module holds the cache and runs its background reads under the server
// lifetime. It mounts no routes; the routes that serve pickers read through Get.
type Module struct {
	d       Deps
	store   store
	workers module.Workers

	// saveMu keeps Expire from landing between a save's check of expired and
	// its write. Reads of saved lists never wait for it. Locked before mu.
	saveMu sync.Mutex

	mu      sync.Mutex
	reads   uint64 // platform reads started; each is numbered from it
	expired uint64 // reads up to this number started before Expire, so are stale
	// expiring counts Expire calls that have not reached the database, or never
	// did. Meanwhile the times of saved lists mean nothing.
	expiring int
	entries  map[Key]*entry
}

type entry struct {
	resp       *platforms.SessionModelsResponse
	read       uint64    // number of the platform read; zero when lent or saved
	fetched    time.Time // zero when stale
	retryAt    time.Time // after a failed refresh; zero otherwise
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
	return &Module{d: d, store: store{d.DB}, entries: map[Key]*entry{}}
}

func (*Module) Name() string         { return "session-models" }
func (*Module) Routes(module.Router) {}
func (m *Module) Run(ctx context.Context) {
	m.workers.Bind(ctx)
	defer m.workers.Close()
	<-ctx.Done()
}

// Get returns the cached list, or the platform's saved one, and starts a
// background read when it is older than MaxAge or borrowed. Only a platform
// without any list makes the caller wait. The caller owns the returned copy.
func (m *Module) Get(ctx context.Context, k Key, fetch Fetch) (*platforms.SessionModelsResponse, error) {
	if resp := m.cached(k, fetch); resp != nil {
		return resp, nil
	}
	if saved, expired := m.saved(ctx, k.Platform); saved != nil {
		m.mu.Lock()
		if m.entries[k] == nil {
			e := &entry{resp: lend(saved, k)}
			if saved.key == k && m.expired == expired {
				e.fetched = saved.fetched
			}
			m.insert(k, e)
		}
		m.mu.Unlock()
		if resp := m.cached(k, fetch); resp != nil {
			return resp, nil
		}
	}
	return m.Refresh(ctx, k, fetch)
}

func (m *Module) cached(k Key, fetch Fetch) *platforms.SessionModelsResponse {
	m.mu.Lock()
	defer m.mu.Unlock()
	e := m.entries[k]
	if e == nil {
		return nil
	}
	now := m.d.Now()
	e.used = now
	if !e.refreshing && now.Sub(e.fetched) >= m.d.MaxAge && !now.Before(e.retryAt) {
		e.refreshing = true
		m.reads++
		m.refresh(k, e, m.reads, fetch)
	}
	return clone(e.resp)
}

// Refresh reads the list from its platform now and caches it, for an explicit
// reload. Background reads started earlier cannot replace the result. A failed
// read keeps the list that Get answers with.
func (m *Module) Refresh(ctx context.Context, k Key, fetch Fetch) (*platforms.SessionModelsResponse, error) {
	read := m.begin()
	resp, err := fetch(ctx)
	if err != nil || resp == nil {
		return resp, err
	}
	return clone(m.put(ctx, k, read, resp)), nil
}

// Begin starts a read whose answer holds more than models, so the caller reads
// the platform itself. The returned function caches the list it found.
func (m *Module) Begin() func(context.Context, Key, *platforms.SessionModelsResponse) {
	read := m.begin()
	return func(ctx context.Context, k Key, resp *platforms.SessionModelsResponse) {
		m.put(ctx, k, read, clone(resp))
	}
}

// begin numbers a platform read that starts now.
func (m *Module) begin() uint64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.reads++
	return m.reads
}

// put caches what a read found and returns it. A list from a read that started
// later stays: this one is older, however long it took.
func (m *Module) put(ctx context.Context, k Key, read uint64, resp *platforms.SessionModelsResponse) *platforms.SessionModelsResponse {
	resp = m.complete(ctx, k, resp)
	now := m.d.Now()
	m.mu.Lock()
	old := m.entries[k]
	if old != nil && old.read > read {
		m.mu.Unlock()
		return resp
	}
	m.insert(k, m.fresh(read, now, resp))
	m.mu.Unlock()
	m.save(ctx, k, read, now, resp)
	if old != nil {
		m.announce(k, old.resp, resp)
	}
	return resp
}

// fresh builds the entry for a completed read. A read started before Expire
// may predate the change, so it is stale at once. Called with m.mu held.
func (m *Module) fresh(read uint64, now time.Time, resp *platforms.SessionModelsResponse) *entry {
	e := &entry{resp: resp, read: read}
	if read > m.expired {
		e.fetched = now
	}
	return e
}

// insert replaces k's entry, evicting the least recently read one past
// MaxEntries. Replacing the entry fences any refresh still running for the
// old one. Called with m.mu held.
func (m *Module) insert(k Key, e *entry) {
	if e.used.IsZero() {
		e.used = m.d.Now()
	}
	m.entries[k] = e
	for len(m.entries) > m.d.MaxEntries {
		var oldest Key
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

// announce tells clients that showed old to read again.
func (m *Module) announce(k Key, old, resp *platforms.SessionModelsResponse) {
	if m.d.Changed != nil && !reflect.DeepEqual(old, resp) {
		m.d.Changed(k)
	}
}

// Expire marks every list stale, saved ones included, so the next read of each
// is still answered at once but asks its platform again. Use it when shared
// inputs such as favorites or an account's sign-in change.
func (m *Module) Expire() {
	m.saveMu.Lock()
	defer m.saveMu.Unlock()
	m.mu.Lock()
	m.reads++
	m.expired = m.reads
	m.expiring++
	for _, e := range m.entries {
		e.fetched, e.retryAt = time.Time{}, time.Time{}
	}
	m.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), storeTimeout)
	defer cancel()
	if err := m.store.expire(ctx); err != nil {
		log.WithError(err).Warn("the saved model lists were not marked stale")
		return
	}
	m.mu.Lock()
	m.expiring--
	m.mu.Unlock()
}

// refresh replaces e in the background. Called with m.mu held.
func (m *Module) refresh(k Key, e *entry, read uint64, fetch Fetch) {
	started := m.workers.Go(func(ctx context.Context) {
		module.RunWithRecover("session models refresh", func() {
			ctx, cancel := context.WithTimeout(ctx, refreshTimeout)
			defer cancel()
			resp, err := fetch(ctx)
			m.finishRefresh(ctx, k, e, read, resp, err)
		})
	})
	if !started {
		e.refreshing = false
	}
}

func (m *Module) finishRefresh(ctx context.Context, k Key, e *entry, read uint64, resp *platforms.SessionModelsResponse, err error) {
	if err != nil || resp == nil {
		// Keep answering with the last known list; a read after retryDelay, or
		// after Expire, tries again.
		m.mu.Lock()
		e.refreshing, e.fetched = false, time.Time{}
		if read > m.expired {
			e.retryAt = m.d.Now().Add(retryDelay)
		}
		m.mu.Unlock()
		log.WithError(err).WithFields(log.Fields{"platform": k.Platform, "session_id": k.SessionID, "directory": k.Directory}).
			Warn("refreshing the cached model list failed")
		return
	}
	resp = m.complete(ctx, k, resp)
	now := m.d.Now()
	m.mu.Lock()
	if m.entries[k] != e {
		m.mu.Unlock()
		return
	}
	next := m.fresh(read, now, resp)
	next.used = e.used
	m.insert(k, next)
	m.mu.Unlock()
	m.save(ctx, k, read, now, resp)
	m.announce(k, e.resp, resp)
}

// saved returns the platform's saved list, or nil, and the value of expired its
// timestamp takes into account. It does not wait for writers: a list read while
// Expire runs is returned as stale.
func (m *Module) saved(ctx context.Context, platform string) (*savedList, uint64) {
	m.mu.Lock()
	expired, expiring := m.expired, m.expiring > 0
	m.mu.Unlock()
	saved, err := m.store.load(ctx, platform)
	if err != nil {
		if ctx.Err() == nil {
			log.WithError(err).WithField("platform", platform).Warn("the saved model list is unavailable")
		}
		return nil, expired
	}
	if saved != nil && expiring {
		saved.fetched = staleTime
	}
	return saved, expired
}

// save keeps a complete list for the platform. A list without provider data,
// from a platform that was not running, would only hide a better one. A read
// started before Expire is saved as stale.
func (m *Module) save(ctx context.Context, k Key, read uint64, fetched time.Time, resp *platforms.SessionModelsResponse) {
	if !resp.HasProviders || len(resp.Models) == 0 {
		return
	}
	// The list is read already: a caller that left must not lose it.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), storeTimeout)
	defer cancel()
	m.saveMu.Lock()
	defer m.saveMu.Unlock()
	m.mu.Lock()
	if read <= m.expired {
		fetched = staleTime
	}
	m.mu.Unlock()
	if err := m.store.save(ctx, k, fetched, resp); err != nil {
		log.WithError(err).WithField("platform", k.Platform).Warn("the model list was not saved")
	}
}

// complete adds what the platform's last complete list knows to a list read
// without provider data, which holds only models used before.
func (m *Module) complete(ctx context.Context, k Key, resp *platforms.SessionModelsResponse) *platforms.SessionModelsResponse {
	if resp.HasProviders {
		return resp
	}
	saved, _ := m.saved(ctx, k.Platform)
	if saved == nil {
		return resp
	}
	type ref struct{ provider, model string }
	known := lend(saved, k).Models
	index := make(map[ref]int, len(known))
	for i, model := range known {
		index[ref{model.Provider, model.Model}] = i
	}
	out := *resp
	out.Models = make([]platforms.SessionModel, 0, len(resp.Models)+len(known))
	used := make([]bool, len(known))
	for _, model := range resp.Models {
		if i, ok := index[ref{model.Provider, model.Model}]; ok {
			used[i] = true
			if model.ProviderName == "" {
				model.ProviderName = known[i].ProviderName
			}
			if model.ModelName == "" {
				model.ModelName = known[i].ModelName
			}
			if model.Reasoning == nil {
				model.Reasoning = known[i].Reasoning
			}
		}
		out.Models = append(out.Models, model)
	}
	for i, model := range known {
		if !used[i] {
			model.RecentRank, model.IsSessionDefault, model.IsFavorite = 0, false, false
			out.Models = append(out.Models, model)
		}
	}
	return &out
}

// lend returns the saved list as k may see it. Defaults and recent models
// belong to one session. Reasoning levels, availability and provider defaults
// can come from a directory's configuration, so only that directory keeps
// them. Without them HasProviders is false, and clients flag no model as
// unavailable.
func lend(saved *savedList, k Key) *platforms.SessionModelsResponse {
	out := clone(saved.resp)
	if saved.key == k {
		return out
	}
	out.SessionDefault = ""
	sameDirectory := k.Directory != "" && saved.key.Directory == k.Directory
	if !sameDirectory {
		out.HasProviders, out.ProviderDefaults = false, nil
	}
	for i := range out.Models {
		model := &out.Models[i]
		model.RecentRank, model.IsSessionDefault = 0, false
		if !sameDirectory {
			model.IsProviderDefault, model.Reasoning, model.IsDefaultEligible, model.IsAvailable = false, nil, nil, true
		}
	}
	return out
}

// clone copies the parts callers may modify: the model slice and defaults map.
func clone(resp *platforms.SessionModelsResponse) *platforms.SessionModelsResponse {
	out := *resp
	out.Models = slices.Clone(resp.Models)
	out.ProviderDefaults = maps.Clone(resp.ProviderDefaults)
	return &out
}
