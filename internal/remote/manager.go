package remote

import (
	"context"
	"errors"
	"os"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	log "github.com/sirupsen/logrus"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/hostsvc"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/state"
)

// Manager owns the hub-side remote connections: it loads saved remotes
// from state.db, dials each one, registers a remotePlatform in the
// platforms.Registry and a remoteHost in the hostsvc.Router as each
// connects, and keeps the per-remote project inventory cache (Phase 8).
//
// It is the single place that knows about RemoteConn lifecycle; the rest
// of the server sees only Platform/Host adapters via the registry/router.
type Manager struct {
	registry *platforms.Registry
	router   *hostsvc.Router
	store    *state.DB
	base     string // default local platform for target selection

	// baseCtx is the manager's own lifetime context, replaced in Start.
	// Background connect goroutines derive from it (not a request ctx)
	// so a reconnect triggered by an HTTP handler isn't cancelled the
	// instant the handler returns.
	baseCtx     context.Context
	cancel      context.CancelFunc
	lifecycleMu sync.Mutex
	connectors  sync.WaitGroup
	stopped     bool

	mu      sync.RWMutex
	remotes map[int64]*managedRemote // keyed by hub-local id

	// healthOwner is the dial whose outcome may be saved for a hub-local id:
	// the latest one since the remote was last edited. Unlike remotes it
	// survives a disconnect. healthMu also spans the writes it guards.
	healthMu    sync.Mutex
	healthOwner map[int64]*managedRemote

	// inventory caches each connected remote's project list, keyed by
	// remote instance ID. Refreshed on connect and on a periodic timer
	// (AD-8). Used by ResolveProjectTargets and the router's dir resolver.
	invMu     sync.RWMutex
	inventory map[string][]ProjectIdentity

	// beforeAdapterRegister, when non-nil, runs in the supervisor after a
	// successful connect and before the remote's adapters are published
	// and registered. Test seam for pinning the
	// disconnect-during-registration interleaving; nil in production. Set
	// before Start.
	beforeAdapterRegister func()
	refreshInventories    func(context.Context)
	// managedSettings builds the snapshot sent to managed remotes; nil
	// sends none. See UseManagedSettings.
	managedSettings        func(context.Context) (state.ManagedSettings, error)
	managedSettingsApplied func()
}

// managedRemote bundles a RemoteConn with its registered adapters and the
// hub-side config row it came from.
type managedRemote struct {
	localID   int64
	conn      *RemoteConn
	platforms []*remotePlatform
	host      *remoteHost
	name      string // hub display name (live)
	// settingsMu serializes managed-settings pushes; settingsStatus holds
	// the last result (a ManagedSettings* constant).
	settingsMu     sync.Mutex
	settingsStatus atomic.Value
}

// NewManager creates a Manager. base is the default local platform for targets.
func NewManager(registry *platforms.Registry, router *hostsvc.Router, store *state.DB, base string) *Manager {
	ctx, cancel := context.WithCancel(context.Background())
	m := &Manager{
		registry:  registry,
		router:    router,
		store:     store,
		base:      base,
		baseCtx:   ctx,
		cancel:    cancel,
		remotes:   make(map[int64]*managedRemote),
		inventory: make(map[string][]ProjectIdentity),
	}
	// Back the router's ForDir with the inventory cache so a dir that
	// unambiguously matches a remote's known project resolves to that
	// remote's Host (AD-16/AD-8).
	router.SetDirResolver(m.resolveDir)
	return m
}

// Start loads saved remotes and dials the enabled ones in the background.
// Returns immediately; connections progress asynchronously so a slow or
// offline remote never blocks startup (NFR-1).
func (m *Manager) Start(ctx context.Context) {
	m.lifecycleMu.Lock()
	if m.stopped {
		m.lifecycleMu.Unlock()
		return
	}
	m.cancel()
	m.baseCtx, m.cancel = context.WithCancel(ctx)
	m.lifecycleMu.Unlock()
	if m.store == nil {
		return
	}
	rows, err := m.store.ListRemotes(ctx)
	if err != nil {
		log.WithError(err).Warn("remote: loading saved remotes")
		return
	}
	for _, r := range rows {
		if !r.Enabled {
			continue
		}
		m.dial(ctx, r)
	}
}

// RunInventoryLoop periodically refreshes every connected remote's project
// inventory until ctx is cancelled (AD-8). The inventory backs directory
// ownership routing, so it remains active without a browser client.
func (m *Manager) RunInventoryLoop(ctx context.Context, interval time.Duration) {
	defer m.stopInventoryObservation(ctx)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			m.observeInventories(ctx, interval)
		}
	}
}

// dial connects a single remote in the background and registers its
// adapters on success.
func (m *Manager) dial(ctx context.Context, r state.Remote) {
	token, err := m.store.RemoteToken(ctx, r.LocalID)
	if err != nil {
		log.WithError(err).WithField("remote_local_id", r.LocalID).Warn("remote: reading token")
		return
	}
	conn := NewRemoteConn(r.Address, token)
	mr := &managedRemote{localID: r.LocalID, conn: conn, name: displayName(r)}

	m.lifecycleMu.Lock()
	if m.stopped {
		m.lifecycleMu.Unlock()
		return
	}
	m.setHealthOwner(r.LocalID, mr)
	m.mu.Lock()
	// Replace any existing managed remote for this id.
	if old, ok := m.remotes[r.LocalID]; ok {
		m.unregisterLocked(old)
	}
	m.remotes[r.LocalID] = mr
	m.mu.Unlock()

	m.connectors.Add(1)
	ctx = m.baseCtx
	m.lifecycleMu.Unlock()
	go func() {
		defer m.connectors.Done()
		m.connectAndRegister(ctx, mr, r.LocalID)
	}()
}

// reconnect backoff bounds. Auth failures are not retried (a restart won't
// fix a bad token). An incompatible version is retried at the maximum delay,
// because either machine can be upgraded later. Everything else (offline/dial
// errors) is retried with capped exponential backoff.
// reconnectBaseDelay is a var so tests can shrink it.
var (
	reconnectBaseDelay = 2 * time.Second
	reconnectMaxDelay  = 60 * time.Second
)

// connectAndRegister supervises a single remote for the manager's
// lifetime: it (re)connects with backoff, registers adapters on success,
// waits for the transport to drop, then reconnects. This handles a remote
// that is offline at startup and one that restarts later (which gets a
// fresh instance ID, so adapters are torn down and re-registered).
func (m *Manager) connectAndRegister(ctx context.Context, mr *managedRemote, localID int64) {
	delay := reconnectBaseDelay
	// loggedFailure suppresses per-retry log spam: we log the first failure
	// of a streak, or a changed reason, and stay quiet until the next
	// successful connect resets it.
	var loggedFailure Health
	for {
		if ctx.Err() != nil || !m.stillManaged(localID, mr) {
			return
		}

		cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		err := mr.conn.Connect(cctx)
		cancel()
		if err != nil {
			m.persistHealth(ctx, mr)
			// A bad token won't be fixed by retrying; stop and leave the
			// health reason visible.
			health := mr.conn.Health()
			if health == HealthAuthFailed {
				log.WithError(err).WithField("remote_local_id", localID).Warn("remote: connect failed, not retrying")
				return
			}
			wait := delay
			delay = nextDelay(delay)
			if health == HealthIncompatible {
				wait, delay = reconnectMaxDelay, reconnectBaseDelay
			}
			entry := log.WithError(err).WithFields(log.Fields{
				"remote_local_id": localID,
				"retry":           wait,
			})
			if loggedFailure == health {
				entry.Debug("remote: connect failed, retrying")
			} else {
				entry.Warn("remote: connect failed, retrying")
				loggedFailure = health
			}
			if !sleepCtx(ctx, wait) {
				return
			}
			continue
		}
		delay = reconnectBaseDelay
		loggedFailure = ""

		if m.beforeAdapterRegister != nil {
			m.beforeAdapterRegister()
		}
		// INVARIANT: nothing invoked while m.mu is held may call back
		// into the Manager. This closure does — displayNameFor takes
		// m.mu.RLock, and sync.RWMutex is not reentrant (see
		// nameForRemoteIDLocked). publishAdapters below hands the
		// platform to registry.Register while holding m.mu; that is
		// safe only because Register *stores* the adapter and never
		// calls it. Anything added there (or in router.RegisterRemote)
		// that reads a platform's display name self-deadlocks while
		// holding m.mu, stalling every remote operation.
		var adapters []*remotePlatform
		for _, base := range mr.conn.Platforms() {
			adapters = append(adapters, newRemotePlatform(mr.conn, base, func() string {
				return m.displayNameFor(localID)
			}).withPluginReferences(m.store))
		}
		host := newRemoteHost(mr.conn)
		prefetchCapabilities(ctx, localID, adapters, host)
		if !m.publishAdapters(localID, mr, adapters, host) {
			// Superseded while connecting, or an unusable handshake: a
			// newer dial or a disconnect/removal owns this id now. Record
			// the connect we did make, drop the transport we just brought
			// up, and stop supervising.
			m.persistHealth(ctx, mr)
			mr.conn.Close()
			return
		}
		m.persistHealth(ctx, mr)
		m.refreshInventory(ctx, mr)
		m.pushManagedSettings(ctx, mr)

		log.WithFields(log.Fields{
			"remote_local_id": localID,
			"remote_id":       mr.conn.RemoteID(),
			"hostname":        mr.conn.Hostname(),
		}).Info("remote: connected")

		// Block until the transport drops (remote restart / network
		// loss), then tear down the now-stale adapters and reconnect.
		m.waitForDropWithSessionChanges(ctx, mr, adapters)
		if ctx.Err() != nil || !m.stillManaged(localID, mr) {
			return
		}
		m.unregisterAdapters(mr)
		mr.conn.markOffline()
		m.persistHealth(ctx, mr)
		log.WithField("remote_local_id", localID).Info("remote: disconnected, reconnecting")
	}
}

// prefetchCapabilities reads the capabilities of a freshly connected
// remote's adapters before they are published, so request paths serve them
// from the connection's cache. It runs outside m.mu (capability probes must
// never run under it) and bounds the whole probe by capabilitiesTimeout. A
// failure is logged and left for a bounded retry on first use.
func prefetchCapabilities(ctx context.Context, localID int64, adapters []*remotePlatform, host *remoteHost) {
	ctx, cancel := context.WithTimeout(ctx, capabilitiesTimeout)
	defer cancel()
	for _, platform := range adapters {
		if _, err := platform.loadCapabilities(ctx); err != nil {
			log.WithError(err).WithFields(log.Fields{"remote_local_id": localID, "platform": platform.ID(), "platform_type": platform.NativeKind()}).Warn("remote: prefetch platform capabilities failed")
		}
	}
	if _, err := host.loadCapabilities(ctx); err != nil {
		log.WithError(err).WithField("remote_local_id", localID).Warn("remote: prefetch host capabilities failed")
	}
}

// publishAdapters publishes mr's adapters and registers them with the
// registry/router, but only while mr is still the managed remote for
// localID and the handshake yielded a usable remote ID. Returns false
// otherwise, in which case nothing was registered and the caller must
// stop supervising mr.
//
// Ownership is checked and the registration performed in one critical
// section, because the two must be atomic with respect to disconnect():
// with the check, the publication and the registration as separate steps,
// a disconnect landing in between removed the manager entry first (finding
// nothing registered yet, so unregisterLocked was a no-op) and this
// goroutine then registered adapters that no manager entry was left to
// remove — a stale platform/host wired to a dead connection forever.
// Serialising on m.mu means a concurrent disconnect either runs first (we
// see we're superseded and register nothing) or runs after (it tears down
// exactly what we published).
//
// LOCK ORDER: m.mu is held across registry.Register / router.
// RegisterRemote. That order is not introduced here — unregisterLocked
// has always run registry.Unregister, router.UnregisterRemote and
// conn.Close under m.mu, on all three of its callers (dial, disconnect,
// Stop). Hoisting only this call-out behind a separate outer mutex would
// therefore leave the coupling in place while adding a lock, so the
// single critical section stays. What holds it up is one invariant, and
// the code depends on it rather than on the reviewer noticing:
//
//	INVARIANT: nothing reached from inside m.mu may call back into the
//	Manager. registry.Register and router.RegisterRemote only store the
//	adapter; the platform's display-name closure (see connectAndRegister)
//	*does* re-enter (m.mu.RLock), so a registry/router hook that ever
//	calls it — or any capability probe on the host — self-deadlocks here,
//	holding m.mu against every other remote operation.
//
// Breaking that invariant means moving both this and unregisterLocked's
// call-outs out from under m.mu behind one outermost registration mutex,
// not patching this function alone.
func (m *Manager) publishAdapters(localID int64, mr *managedRemote, adapters []*remotePlatform, host *remoteHost) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.remotes[localID] != mr {
		return false
	}
	// No remote ID means the handshake gave us nothing to address the
	// remote by: the compound platform id would be "r-:opencode" and
	// there is no router key at all. Register neither half rather than
	// half of it — an unaddressable platform is a leak, not a degraded
	// mode.
	rid := mr.conn.RemoteID()
	if rid == "" {
		log.WithField("remote_local_id", localID).Warn("remote: connected without an instance ID; not registering adapters")
		return false
	}
	// Two remotes claiming one instance ID would share a compound platform
	// id and a router key, so publishing the second silently rebinds every
	// session, terminal and worktree operation for the first to the wrong
	// machine — and a later disconnect of either would unregister the
	// survivor's entries. Refuse the newcomer and mark it, so the operator
	// sees why it never came up instead of a healthy remote with no
	// sessions. RemoteConn.RemoteID/setHealth take only the conn's own
	// lock, so this respects publishAdapters' no-reentry invariant.
	for otherLocalID, other := range m.remotes {
		if otherLocalID == localID || other.host == nil || other.conn == nil {
			continue
		}
		if other.conn.RemoteID() == rid {
			mr.conn.setHealth(HealthDuplicateID)
			log.WithFields(log.Fields{
				"remote_local_id":             localID,
				"conflicting_remote_local_id": otherLocalID,
				"remote_id":                   rid,
			}).Warn("remote: duplicate instance ID; not registering adapters")
			return false
		}
	}
	// mr.platforms / mr.host are read under m.mu by sessionCount and
	// unregisterLocked, so publish them under the same lock — a
	// concurrent Stop()/disconnect() must never observe a half-written
	// adapter pair.
	mr.platforms, mr.host = adapters, host
	for i, platform := range adapters {
		if err := m.registry.RegisterConnection(platform.ID(), platform); err != nil {
			for _, registered := range adapters[:i] {
				m.registry.Unregister(registered.ID())
			}
			mr.platforms, mr.host = nil, nil
			log.WithError(err).WithFields(log.Fields{"remote_local_id": mr.localID, "platform": platform.ID()}).Warn("remote: connection registration refused")
			return false
		}
	}
	m.router.RegisterRemote(rid, host)
	return true
}

// stillManaged reports whether mr is the current managed remote for
// localID. A superseding dial (Reconnect/Update) or a disconnect replaces
// or removes it, which must stop this supervisor.
func (m *Manager) stillManaged(localID int64, mr *managedRemote) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.remotes[localID] == mr
}

// unregisterAdapters removes a managed remote's registry/router entries
// (without closing the conn, which the supervisor keeps to reconnect).
// Clears the fields under m.mu for the same reason the supervisor
// publishes them under it, then does the deregistration outside.
func (m *Manager) unregisterAdapters(mr *managedRemote) {
	m.mu.Lock()
	adapters, host := mr.platforms, mr.host
	mr.platforms, mr.host = nil, nil
	m.mu.Unlock()

	for _, platform := range adapters {
		m.registry.Unregister(platform.ID())
	}
	if host != nil && mr.conn != nil {
		if rid := mr.conn.RemoteID(); rid != "" {
			m.router.UnregisterRemote(rid)
			m.evictInventory(rid)
		}
	}
}

// evictInventory drops a remote's cached project list. Must happen
// wherever the router entry is dropped: resolveDir would otherwise keep
// mapping the remote's dirs to a dead remote ID, which ForDir then
// degrades to the local host — silently running the action on the hub.
func (m *Manager) evictInventory(remoteID string) {
	m.invMu.Lock()
	delete(m.inventory, remoteID)
	m.invMu.Unlock()
}

// sleepCtx sleeps for d unless ctx is cancelled first. Returns false if
// cancelled.
func sleepCtx(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

// nextDelay doubles d up to reconnectMaxDelay.
func nextDelay(d time.Duration) time.Duration {
	d *= 2
	if d > reconnectMaxDelay {
		return reconnectMaxDelay
	}
	return d
}

// refreshInventory fetches a connected remote's project inventory and
// stores it in the cache keyed by the remote's instance ID (AD-8).
func (m *Manager) refreshInventory(ctx context.Context, mr *managedRemote) {
	m.mu.RLock()
	host := mr.host
	m.mu.RUnlock()
	if host == nil || mr.conn.RemoteID() == "" {
		return
	}
	cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	idents, err := host.ProjectIdentities(cctx)
	if err != nil {
		return
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.remotes[mr.localID] != mr || mr.host != host {
		return
	}
	m.invMu.Lock()
	m.inventory[mr.conn.RemoteID()] = idents
	m.invMu.Unlock()
}

// resolveDir maps an absolute directory to the owning remote ID, or ""
// for local. A dir that exactly matches the known project path of one remote
// resolves to that remote, unless the dir also exists on the hub or another
// remote lists it (AD-16b prefers explicit owner refs; this is the ForDir
// inference fallback).
func (m *Manager) resolveDir(dir string) string {
	if dir == "" {
		return ""
	}
	owner := m.soleInventoryOwner(dir)
	if owner == "" {
		return ""
	}
	// Any other result, such as a permission error, leaves open that the hub
	// has the checkout.
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		return ""
	}
	return owner
}

// soleInventoryOwner returns the only remote whose inventory lists dir, or ""
// when none or several do.
func (m *Manager) soleInventoryOwner(dir string) string {
	m.invMu.RLock()
	defer m.invMu.RUnlock()
	owner := ""
	for remoteID, idents := range m.inventory {
		if !slices.ContainsFunc(idents, func(p ProjectIdentity) bool { return p.Dir == dir }) {
			continue
		}
		if owner != "" {
			return ""
		}
		owner = remoteID
	}
	return owner
}

func (m *Manager) setHealthOwner(localID int64, mr *managedRemote) {
	m.healthMu.Lock()
	defer m.healthMu.Unlock()
	if m.healthOwner == nil {
		m.healthOwner = make(map[int64]*managedRemote)
	}
	m.healthOwner[localID] = mr
}

// persistHealth writes the connection outcome back to state.db, unless the
// remote was edited or dialed again since mr started.
func (m *Manager) persistHealth(ctx context.Context, mr *managedRemote) {
	if m.store == nil {
		return
	}
	m.healthMu.Lock()
	defer m.healthMu.Unlock()
	if m.healthOwner[mr.localID] != mr {
		return
	}
	conn := mr.conn
	_ = m.store.SetRemoteHealth(
		context.WithoutCancel(ctx),
		mr.localID,
		conn.RemoteID(),
		string(conn.Health()),
		conn.Hostname(),
		conn.ProtocolVersion(),
		conn.LastSeen().UnixMilli(),
	)
}

// displayNameFor returns the live display name for a managed remote.
func (m *Manager) displayNameFor(localID int64) string {
	m.mu.RLock()
	mr, ok := m.remotes[localID]
	var name string
	var conn *RemoteConn
	if ok {
		// mr.name is written by updateName under m.mu; read it here.
		name, conn = mr.name, mr.conn
	}
	m.mu.RUnlock()
	if name != "" {
		return name
	}
	if conn != nil {
		return conn.Hostname()
	}
	return "remote"
}

// unregisterLocked tears down a managed remote's adapters. Caller holds m.mu.
func (m *Manager) unregisterLocked(mr *managedRemote) {
	for _, platform := range mr.platforms {
		m.registry.Unregister(platform.ID())
	}
	mr.platforms = nil
	if mr.host != nil && mr.conn != nil {
		if rid := mr.conn.RemoteID(); rid != "" {
			m.router.UnregisterRemote(rid)
			m.evictInventory(rid)
		}
	}
	mr.host = nil
	if mr.conn != nil {
		mr.conn.Close()
	}
}

// Stop waits for every connector to finish before tearing down its adapters.
func (m *Manager) Stop() {
	m.lifecycleMu.Lock()
	if !m.stopped {
		m.stopped = true
		m.cancel()
	}
	m.lifecycleMu.Unlock()
	m.connectors.Wait()

	m.mu.Lock()
	defer m.mu.Unlock()
	for _, mr := range m.remotes {
		m.unregisterLocked(mr)
	}
	m.remotes = make(map[int64]*managedRemote)
}

// Conn returns the RemoteConn for a hub-local id, if managed.
func (m *Manager) Conn(localID int64) (*RemoteConn, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	mr, ok := m.remotes[localID]
	if !ok {
		return nil, false
	}
	return mr.conn, true
}

// RemoteStatus is the hub-facing view of one configured remote, merging
// the persisted config with the live connection state. Tokens are never
// included.
type RemoteStatus struct {
	LocalID         int64  `json:"localId"`
	RemoteID        string `json:"remoteId,omitempty"`
	DisplayName     string `json:"displayName"`
	Address         string `json:"address"`
	Enabled         bool   `json:"enabled"`
	Health          string `json:"health"`
	Hostname        string `json:"hostname"`
	ProtocolVersion int    `json:"protocolVersion"`
	LastSeen        int64  `json:"lastSeen"`
	SessionCount    int    `json:"sessionCount"`
	// ManagedSettings is the last settings push result while connected:
	// applied, not-managed, unsupported or failed.
	ManagedSettings string `json:"managedSettings,omitempty"`
}

// List returns the status of every configured remote, merging persisted
// rows with live health from the active connections.
func (m *Manager) List(ctx context.Context) ([]RemoteStatus, error) {
	if m.store == nil {
		return nil, nil
	}
	rows, err := m.store.ListRemotes(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]RemoteStatus, 0, len(rows))
	for _, r := range rows {
		st := RemoteStatus{
			LocalID:         r.LocalID,
			RemoteID:        r.RemoteID,
			DisplayName:     r.DisplayName,
			Address:         r.Address,
			Enabled:         r.Enabled,
			Health:          r.LastHealth,
			Hostname:        r.Hostname,
			ProtocolVersion: r.ProtocolVersion,
			LastSeen:        r.LastSeen,
		}
		// Overlay live state when connected.
		if conn, ok := m.Conn(r.LocalID); ok {
			st.Health = string(conn.Health())
			if conn.RemoteID() != "" {
				st.RemoteID = conn.RemoteID()
			}
			if conn.Hostname() != "" {
				st.Hostname = conn.Hostname()
			}
			st.SessionCount = m.sessionCount(r.LocalID)
			st.ManagedSettings = m.managedSettingsStatus(r.LocalID)
		}
		out = append(out, st)
	}
	return out, nil
}

func (m *Manager) managedSettingsStatus(localID int64) string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if mr, ok := m.remotes[localID]; ok && mr.conn.Client() != nil {
		return mr.managedSettingsStatus()
	}
	return ""
}

// sessionCount returns the number of sessions currently known for a
// managed remote (from the platform adapter's ownership cache).
func (m *Manager) sessionCount(localID int64) int {
	m.mu.RLock()
	mr, ok := m.remotes[localID]
	var adapters []*remotePlatform
	if ok {
		adapters = mr.platforms
	}
	m.mu.RUnlock()
	count := 0
	for _, platform := range adapters {
		platform.mu.RLock()
		count += len(platform.owned)
		platform.mu.RUnlock()
	}
	return count
}

// Add persists a new remote and dials it in the background. Returns the
// new hub-local id.
func (m *Manager) Add(ctx context.Context, address, token, displayName string) (int64, error) {
	id, err := m.store.AddRemote(ctx, address, token, displayName)
	if err != nil {
		return 0, err
	}
	r, err := m.store.GetRemote(ctx, id)
	if err != nil {
		return id, err
	}
	m.dial(ctx, r)
	return id, nil
}

// Update edits a remote's config and reconnects with the new settings.
func (m *Manager) Update(ctx context.Context, localID int64, displayName, address string, enabled bool, token *string) error {
	if err := m.updateConfig(ctx, localID, displayName, address, enabled, token); err != nil {
		return err
	}
	m.updateName(localID, displayName)
	return m.Reconnect(ctx, localID)
}

// updateConfig saves the new config and stops earlier dials from saving their
// outcome, in one step so none can land on the edited row.
func (m *Manager) updateConfig(ctx context.Context, localID int64, displayName, address string, enabled bool, token *string) error {
	m.healthMu.Lock()
	defer m.healthMu.Unlock()
	if err := m.store.UpdateRemoteConfig(ctx, localID, displayName, address, enabled, token); err != nil {
		return err
	}
	delete(m.healthOwner, localID)
	return nil
}

// updateName refreshes the live display name on a managed remote.
func (m *Manager) updateName(localID int64, name string) {
	m.mu.Lock()
	if mr, ok := m.remotes[localID]; ok {
		mr.name = name
	}
	m.mu.Unlock()
}

// Reconnect tears down and re-dials a remote (or disconnects it when
// disabled).
func (m *Manager) Reconnect(ctx context.Context, localID int64) error {
	r, err := m.store.GetRemote(ctx, localID)
	if err != nil {
		return err
	}
	m.disconnect(localID)
	if !r.Enabled {
		return nil
	}
	m.dial(ctx, r)
	return nil
}

// Remove disconnects and deletes a remote.
func (m *Manager) Remove(ctx context.Context, localID int64) error {
	m.disconnect(localID)
	m.healthMu.Lock()
	delete(m.healthOwner, localID)
	m.healthMu.Unlock()
	return m.store.DeleteRemote(ctx, localID)
}

// disconnect tears down a managed remote's connection and adapters.
func (m *Manager) disconnect(localID int64) {
	m.mu.Lock()
	if mr, ok := m.remotes[localID]; ok {
		m.unregisterLocked(mr)
		delete(m.remotes, localID)
	}
	m.mu.Unlock()
}

// TargetCandidate is one machine that has a given project checked out,
// returned by ResolveProjectTargets for the new-session machine picker (AD-15).
type TargetCandidate struct {
	CloneURL   string `json:"cloneUrl,omitempty"`
	RemoteID   string `json:"remoteId"`
	RemoteName string `json:"remoteName"`
	Platform   string `json:"platform"`
	Dir        string `json:"dir"`
}

// EnabledRemotes returns the connected remotes as picker candidates,
// regardless of whether they have the project — used for the zero-match
// "pick a machine" path (AD-15).
func (m *Manager) EnabledRemotes() []TargetCandidate {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]TargetCandidate, 0, len(m.remotes))
	for _, mr := range m.remotes {
		if mr.conn == nil || mr.conn.RemoteID() == "" || mr.conn.Health() != HealthConnected || len(mr.conn.Platforms()) == 0 {
			continue
		}
		rid := mr.conn.RemoteID()
		platform := ""
		if key := mr.conn.creationPlatform(m.base); key != "" {
			platform = platforms.CompoundPlatformID(rid, key)
		}
		out = append(out, TargetCandidate{
			RemoteID:   rid,
			RemoteName: m.nameForRemoteIDLocked(rid),
			Platform:   platform,
		})
	}
	return out
}

// RemoteProjects returns every connected remote's cached project
// inventory as ProjectStats, tagged with the owning remote's ID, name
// and compound platform id. Aggregate stats (session/token counts) are
// carried over from the remote's inventory records.
func (m *Manager) RemoteProjects() []db.ProjectStats {
	m.invMu.RLock()
	inv := make(map[string][]ProjectIdentity, len(m.inventory))
	for id, idents := range m.inventory {
		inv[id] = idents
	}
	m.invMu.RUnlock()

	var out []db.ProjectStats
	for remoteID, idents := range inv {
		name := m.nameForRemoteID(remoteID)
		for _, p := range idents {
			base := p.Platform
			var platform string
			if base == "" {
				platform = m.remoteCreationPlatform(remoteID, m.base)
			} else {
				platform = platforms.CompoundPlatformID(remoteID, base)
			}
			out = append(out, db.ProjectStats{
				AssociatedDirectory: p.AssociatedDirectory,
				PrivatePlugin:       p.PrivatePlugin,
				Directory:           p.Dir,
				UpstreamKeys:        identityUpstreams(p),
				SessionCount:        p.SessionCount,
				MessageCount:        p.MessageCount,
				LastUsed:            p.LastUsed,
				TotalTokensIn:       p.TotalTokensIn,
				TotalTokensOut:      p.TotalTokensOut,
				TotalCost:           p.TotalCost,
				RemoteID:            remoteID,
				RemoteName:          name,
				Platform:            platform,
			})
		}
	}
	return out
}

// nameForRemoteID returns the display name for a connected remote.
func (m *Manager) nameForRemoteID(remoteID string) string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.nameForRemoteIDLocked(remoteID)
}

// nameForRemoteIDLocked is nameForRemoteID for callers already holding
// m.mu. Go's RWMutex is not reentrant: a writer arriving between an
// outer RLock and a nested one blocks both, deadlocking the manager.
func (m *Manager) nameForRemoteIDLocked(remoteID string) string {
	for _, mr := range m.remotes {
		if mr.conn != nil && mr.conn.RemoteID() == remoteID {
			if mr.name != "" {
				return mr.name
			}
			return mr.conn.Hostname()
		}
	}
	return remoteID
}

// displayName picks the hub display name for a remote row: the explicit
// name, else the reported hostname, else the address.
func displayName(r state.Remote) string {
	if r.DisplayName != "" {
		return r.DisplayName
	}
	if r.Hostname != "" {
		return r.Hostname
	}
	return r.Address
}

// PublishedHost returns the Host published for one configured remote and
// the instance ID it was published under, read together. A connection
// refused as a duplicate instance ID never publishes, so its row cannot
// borrow the accepted owner's Host through the shared router key.
func (m *Manager) PublishedHost(localID int64) (hostsvc.Host, string, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if mr, ok := m.remotes[localID]; ok && mr.host != nil {
		return mr.host, mr.conn.RemoteID(), true
	}
	return nil, "", false
}
