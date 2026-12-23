// Package platformsettings persists the local platforms selected for startup.
package platformsettings

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ocman/ocman/internal/hostsvc"
	"github.com/ocman/ocman/internal/httpx"
	"github.com/ocman/ocman/internal/module"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/state"
)

const Default = "opencode,claudecode"
const setting = "platforms.enabled"
const reloadJob = "platform-reload"

type Module struct {
	store             *state.DB
	mu                sync.Mutex
	pending           bool
	recoveryPending   bool
	connectionReloads map[string]struct{}
	active            []string
	reload            func()
	idle              func(context.Context) (bool, error)
	inFlight          int
	admitted          uint64 // Begin calls ever, so a reload sees one raced in
	setup             func() hostsvc.PlatformSetupManager
	named             func() bool
}

func New(store *state.DB) *Module { return &Module{store: store} }
func (m *Module) Name() string    { return "platform-settings" }
func (m *Module) Routes(r module.Router) {
	r.LocalSetting("/api/settings/platforms", m.settings)
	r.LocalSetting("GET /api/settings/platforms/{platform}/setup", m.checkSetup)
	r.LocalSetting("POST /api/settings/platforms/{platform}/install", m.installSetup)
}

func (m *Module) WithSetup(setup func() hostsvc.PlatformSetupManager) *Module {
	m.setup = setup
	return m
}

// WithNamedConnections reports whether named platform connections compose the
// backend. They ignore the saved selection, so saving it is rejected then.
func (m *Module) WithNamedConnections(named func() bool) *Module {
	m.named = named
	return m
}

func (m *Module) Configure(reload func(), active []string, idle func(context.Context) (bool, error)) {
	m.reload, m.active, m.idle = reload, slices.Clone(active), idle
	slices.Sort(m.active)
}

type drainKey struct{}

// DrainContext lets previously queued work finish while new turns are fenced.
func DrainContext(ctx context.Context) context.Context {
	return context.WithValue(ctx, drainKey{}, true)
}

// Begin fences new work only for a settings change. A recovery reload waits for
// natural idleness; its bindings are durable and also apply on restart.
func (m *Module) Begin(ctx context.Context) (func(), error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.pending && ctx.Value(drainKey{}) != true {
		return nil, fmt.Errorf("platform configuration is reloading after active work finishes: %w", platforms.ErrBusy)
	}
	m.inFlight++
	m.admitted++
	return func() { m.mu.Lock(); m.inFlight--; m.mu.Unlock() }, nil
}

// Run attempts a requested reload every second until the platforms are idle.
// Ticks without a request touch only memory, so an idle ocman does not keep
// writing receipts to state.db.
func (m *Module) Run(ctx context.Context) {
	defer module.StopSchedule(ctx, reloadJob)
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	attempted := false
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			if !m.reloadRequested() {
				if attempted { // the request was withdrawn, so no check follows
					module.StopSchedule(ctx, reloadJob)
					attempted = false
				}
				continue
			}
			attempted = true
			var admitted uint64
			ready := false
			module.OnDemand(ctx, reloadJob, "when a platform reload is requested", time.Second, func(ctx context.Context) { admitted, ready = m.readyToReload(ctx) })
			// Reloading cancels ctx. Doing that inside the observed work would
			// record every successful reload as cancelled.
			if ready && m.reloadIfUnchanged(admitted) {
				return
			}
		}
	}
}

func (m *Module) reloadRequested() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.requestedLocked()
}

func (m *Module) requestedLocked() bool {
	return (m.pending || m.recoveryPending) && m.reload != nil
}

// readyToReload checks idleness without the lock, which sends and Settings
// need. It returns the admission count to pass to reloadIfUnchanged.
func (m *Module) readyToReload(ctx context.Context) (uint64, bool) {
	m.mu.Lock()
	if !m.requestedLocked() || m.inFlight != 0 {
		m.mu.Unlock()
		return 0, false
	}
	admitted := m.admitted
	m.mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	idle, err := m.idle(ctx)
	return admitted, err == nil && idle
}

// reloadIfUnchanged reloads only if nothing was admitted since the idle check
// and the request still stands.
func (m *Module) reloadIfUnchanged(admitted uint64) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.requestedLocked() || m.inFlight != 0 || m.admitted != admitted {
		return false
	}
	m.reload()
	return true
}

func validate(enabled []string) error {
	if len(enabled) == 0 {
		return fmt.Errorf("enable at least one platform")
	}
	for i, id := range enabled {
		if _, ok := option(id); !ok {
			return fmt.Errorf("unknown platform %q", id)
		}
		if slices.Contains(enabled[:i], id) {
			return fmt.Errorf("duplicate platform %q", id)
		}
	}
	return nil
}

func Load(ctx context.Context, store *state.DB) ([]string, error) {
	enabled, saved, err := Saved(ctx, store)
	if err == nil && !saved {
		return strings.Split(Default, ","), nil
	}
	return enabled, err
}

// Saved returns the stored selection, or false when none was ever stored.
func Saved(ctx context.Context, store *state.DB) ([]string, bool, error) {
	value, ok, err := store.GetSetting(ctx, setting)
	if err != nil || !ok {
		return nil, false, err
	}
	enabled := strings.Split(value, ",")
	return enabled, true, validate(enabled)
}

func (m *Module) settings(w http.ResponseWriter, r *http.Request) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.store == nil {
		http.Error(w, "platform settings unavailable", http.StatusServiceUnavailable)
		return
	}
	if r.Method == http.MethodPost {
		if m.named != nil && m.named() {
			http.Error(w, "platforms are managed as named connections; use Settings → Platform connections", http.StatusConflict)
			return
		}
		var req struct {
			Enabled []string `json:"enabled"`
		}
		if !httpx.ReadJSON(w, r, 1024, &req) {
			return
		}
		if err := validate(req.Enabled); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		slices.Sort(req.Enabled)
		if err := m.store.SetSetting(r.Context(), setting, strings.Join(req.Enabled, ",")); err != nil {
			httpx.ServerError(w, "saving platform settings", err)
			return
		}
		m.pending = m.reload != nil && !slices.Equal(req.Enabled, m.active)
	} else if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	enabled, err := Load(r.Context(), m.store)
	if err != nil {
		httpx.ServerError(w, "reading platform settings", err)
		return
	}
	httpx.WriteJSON(w, map[string]any{"enabled": enabled, "reloadPending": m.pending || m.recoveryPending, "platforms": Options()})
}
