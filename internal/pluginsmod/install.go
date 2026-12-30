package pluginsmod

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	log "github.com/sirupsen/logrus"

	"github.com/ocman/ocman/internal/httpx"
	"github.com/ocman/ocman/internal/module"
	"github.com/ocman/ocman/internal/plugininstall"
	"github.com/ocman/ocman/internal/remote"
	"github.com/ocman/ocman/internal/state"
	plugins "github.com/ocman/ocman/sdk/protocol"
)

const (
	maxInstallLog      = 32 << 10
	updateCheckAge     = time.Hour
	updateCheckTimeout = 30 * time.Second
	keptInstalls       = 8
)

// installStatus is one installation attempt. It runs in the background because
// a source build outlives any request.
type installStatus struct {
	ID       string `json:"id,omitempty"`
	Status   string `json:"status"` // idle, running, done or failed
	Phase    string `json:"phase,omitempty"`
	Source   string `json:"source,omitempty"`
	PluginID string `json:"pluginId,omitempty"`
	// NeedsReview is set when the installed plugin waits for approval.
	NeedsReview bool   `json:"needsReview,omitempty"`
	Error       string `json:"error,omitempty"`
	Log         string `json:"log,omitempty"`
}

// installState holds the owner's current or latest attempt, and the results of
// recent ones so a client that looks later still finds its own.
type installState struct {
	mu       sync.Mutex
	status   installStatus
	finished []installStatus // oldest first
}

// begin admits one attempt at a time and returns it. The latest attempt may
// already be another one by the time the caller answers its request.
func (s *installState) begin(source string) (installStatus, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.status.Status == "running" {
		return installStatus{}, false
	}
	if s.status.ID != "" {
		s.finished = append(s.finished, s.status)
		s.finished = s.finished[max(0, len(s.finished)-keptInstalls):]
	}
	s.status = installStatus{ID: rand.Text(), Status: "running", Phase: "Checking the source", Source: source}
	return s.status, true
}

func (s *installState) update(change func(*installStatus)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	change(&s.status)
}

// snapshot returns the attempt with id, or the latest one when id is empty. An
// attempt that is no longer known, such as after a restart, is idle.
func (s *installState) snapshot(id string) installStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	status := s.status
	if id != "" && status.ID != id {
		status = installStatus{ID: id}
		if i := slices.IndexFunc(s.finished, func(f installStatus) bool { return f.ID == id }); i >= 0 {
			status = s.finished[i]
		}
	}
	if status.Status == "" {
		status.Status = "idle"
	}
	// Truncation can split a rune, which JSON would replace anyway.
	status.Log = strings.ToValidUTF8(status.Log, "")
	return status
}

// Write keeps the tail of a build's output.
func (s *installState) Write(p []byte) (int, error) {
	s.update(func(status *installStatus) {
		status.Log += string(p)
		status.Log = status.Log[max(0, len(status.Log)-maxInstallLog):]
	})
	return len(p), nil
}

// installMessage is the text a user may see for err.
func installMessage(err error) string {
	var shown plugininstall.Error
	if errors.As(err, &shown) {
		return shown.Error()
	}
	return "The installation failed. See ocman's log on this machine."
}

func (m *Module) installRoutes(r module.Router) {
	local := r.Guards().Localhost
	post := func(operation string) http.HandlerFunc {
		return local(func(w http.ResponseWriter, r *http.Request) {
			var input struct {
				Source string `json:"source"`
				Review string `json:"review"`
			}
			if !httpx.ReadJSON(w, r, httpx.MaxRequestBody, &input) {
				return
			}
			source, _ := json.Marshal(input.Source)
			review, _ := json.Marshal(input.Review)
			m.servePluginOperation(w, r, remote.PluginRequest{Operation: operation, Input: remote.PluginInput{
				Values: map[string]json.RawMessage{"source": source, "review": review}}})
		})
	}
	r.Handle("POST /api/plugins/install/preview", post("install/preview"))
	r.Handle("POST /api/plugins/install", post("install"))
	// Build output is a local diagnostic, like a plugin's stderr.
	r.Handle("GET /api/plugins/install", local(func(w http.ResponseWriter, r *http.Request) {
		attempt, _ := json.Marshal(r.URL.Query().Get("attempt"))
		m.servePluginOperation(w, r, remote.PluginRequest{Operation: "install", Read: true, Input: remote.PluginInput{
			Values: map[string]json.RawMessage{"attempt": attempt}}})
	}))
	r.Handle("GET /api/plugins/updates", func(w http.ResponseWriter, r *http.Request) {
		m.servePluginOperation(w, r, remote.PluginRequest{Operation: "updates", Read: true})
	})
	r.Handle("POST /api/plugins/updates", post("updates"))
}

func (m *Module) localPluginInstall(ctx context.Context, req remote.PluginRequest) (any, error) {
	if m.store == nil {
		return nil, plugins.ErrUnavailable
	}
	switch {
	case req.Operation == "updates":
		return m.pluginUpdates(ctx, !req.Read)
	case req.Operation == "install" && req.Read:
		var attempt string
		if raw, ok := req.Input.Values["attempt"]; ok && json.Unmarshal(raw, &attempt) != nil {
			return nil, plugins.ErrInvalidMessage
		}
		return m.installs.snapshot(attempt), nil
	case req.Read:
		return nil, plugins.ErrInvalidMessage
	}
	var raw, review string
	if json.Unmarshal(req.Input.Values["source"], &raw) != nil || json.Unmarshal(req.Input.Values["review"], &review) != nil {
		return nil, plugins.ErrInvalidMessage
	}
	source, err := plugininstall.ParseSource(raw)
	if req.Operation == "install/preview" {
		// Problems with the repository are an answer, not a transport failure.
		var preview struct {
			Plan  *plugininstall.Plan `json:"plan,omitempty"`
			Error string              `json:"error,omitempty"`
		}
		if err == nil {
			var prepared *plugininstall.Prepared
			if prepared, err = m.installer.Prepare(ctx, source); err == nil {
				defer prepared.Close()
				preview.Plan = &prepared.Plan
			}
		}
		if err != nil {
			log.WithError(err).WithField("source", source.URL).Warn("plugin installation preview failed")
			preview.Error = installMessage(err)
		}
		return preview, nil
	}
	if err != nil || review == "" {
		return nil, plugins.ErrInvalidMessage
	}
	return m.startInstall(ctx, source, review)
}

// startInstall admits one installation at a time on this machine.
func (m *Module) startInstall(ctx context.Context, source plugininstall.Source, review string) (any, error) {
	admitted, ok := m.installs.begin(source.URL)
	if !ok {
		return nil, errPluginConflict
	}
	// What the user saw when confirming. Placement refuses to replace anything
	// else, so an uninstall during a long build is not undone.
	confirmed, err := m.store.ListPlugins(ctx)
	if err != nil {
		m.installs.update(func(s *installStatus) { *s = installStatus{} })
		return nil, err
	}
	started := m.workers.Go(func(ctx context.Context) {
		var id string
		var needsReview bool
		// Survives a panic, which RunWithRecover has already logged.
		err := errors.New("plugin installation panicked")
		module.RunWithRecover("plugin-install", func() { id, needsReview, err = m.install(ctx, source, review, confirmed) })
		if err != nil {
			log.WithError(err).WithFields(log.Fields{"source": source.URL, "plugin_id": id}).Warn("plugin installation failed")
		}
		m.installs.update(func(s *installStatus) {
			s.Phase, s.PluginID, s.NeedsReview = "", id, needsReview
			if s.Status = "done"; err != nil {
				s.Status, s.Error = "failed", installMessage(err)
			}
		})
	})
	if !started {
		m.installs.update(func(s *installStatus) { *s = installStatus{} })
		return nil, plugins.ErrUnavailable
	}
	return admitted, nil
}

func (m *Module) install(ctx context.Context, source plugininstall.Source, review string, confirmed []state.PluginRegistration) (id string, needsReview bool, err error) {
	prepared, err := m.installer.Prepare(ctx, source)
	if err != nil {
		return "", false, err
	}
	defer prepared.Close()
	id = prepared.Manifest.ID
	if prepared.Review != review {
		return id, false, plugininstall.Error("The source changed after you reviewed it. Check it again.")
	}
	dir, err := plugins.DiscoveryDirectory()
	if err != nil {
		return id, false, err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return id, false, err
	}
	// Stage beside the destination so the final rename is atomic. Discovery
	// skips hidden directories.
	stage, err := os.MkdirTemp(dir, ".install-")
	if err != nil {
		return id, false, err
	}
	defer os.RemoveAll(stage)
	phase := "Downloading"
	if prepared.Method != plugininstall.MethodRelease {
		phase = "Building"
	}
	m.installs.update(func(s *installStatus) { s.Phase = phase })
	if _, err := prepared.Stage(ctx, stage, &m.installs); err != nil {
		return id, false, err
	}
	m.installs.update(func(s *installStatus) { s.Phase = "Installing" })
	found, err := plugins.Scan(ctx, stage, nil)
	if err != nil {
		return id, false, err
	}
	if len(found) != 1 || found[0].Err != nil {
		if len(found) == 1 {
			err = found[0].Err
		}
		return id, false, errors.Join(plugininstall.Error("The executable does not describe a plugin this ocman supports. Nothing was installed."), err)
	}
	candidate := found[0]
	if candidate.Description.ID != id {
		return id, false, plugininstall.Error("The executable has a different plugin ID than its manifest. Nothing was installed.")
	}
	for _, grant := range candidate.Description.RequestedGrants {
		if !slices.Contains(prepared.Manifest.Grants, grant) {
			return id, false, plugininstall.Error("The executable requests a grant its manifest does not list: " + grant + ". Nothing was installed.")
		}
	}
	needsReview, err = m.placePlugin(ctx, dir, confirmed, candidate, pluginSource{
		PluginID: id, URL: prepared.Source, Method: prepared.Method, Version: prepared.Version, Commit: prepared.Commit,
		Checksum: candidate.Checksum, InstalledAt: time.Now().UnixMilli(),
	})
	return id, needsReview, err
}

// placePlugin puts a staged executable in the plugin directory and registers
// it. A new plugin stays disabled until approved. Replacing an enabled one is
// the user's reviewed update, so its grants carry over unless the new version
// asks for more; a version that does not start is rolled back.
func (m *Module) placePlugin(ctx context.Context, dir string, confirmed []state.PluginRegistration, candidate plugins.Discovery, source pluginSource) (needsReview bool, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	defer m.kickOutboxes()
	registrations, err := m.store.ListPlugins(ctx)
	if err != nil {
		return false, err
	}
	id := candidate.Description.ID
	target := filepath.Join(dir, filepath.Base(candidate.Path))
	old := findPlugin(registrations, id)
	if installedFile(old) != installedFile(findPlugin(confirmed, id)) {
		return false, plugininstall.Error("This plugin was changed while the new version was prepared. Nothing was installed.")
	}
	if _, waiting := m.pending[id]; waiting {
		return false, plugininstall.Error("Another new version of this plugin is waiting in the plugin directory. Install that one or disable the plugin, then try again.")
	}
	if old != nil {
		switch {
		case old.Health.Status == "conflict":
			return false, plugininstall.Error("Several executables claim this plugin ID. Remove the extra ones and rescan first.")
		case filepath.Dir(old.ExecutablePath) == dir:
			target = old.ExecutablePath
		case !old.Removed:
			return false, plugininstall.Error("This plugin is installed outside the current plugin directory.")
		}
	}
	for _, p := range registrations {
		if p.Description.ID != id && p.ExecutablePath == target {
			return false, plugininstall.Error("Another plugin uses the file name " + filepath.Base(target) + ".")
		}
	}
	_, statErr := os.Lstat(target)
	exists := statErr == nil
	if exists && (old == nil || old.ExecutablePath != target) {
		return false, plugininstall.Error("The plugin directory already has an unregistered " + filepath.Base(target) + ". Rescan, or remove it, first.")
	}
	if exists {
		if err := verifyInstalled(*old); err != nil {
			return false, errors.Join(plugininstall.Error("The installed executable was replaced since the last scan. Rescan plugins, then try again."), err)
		}
	}
	backup := filepath.Join(dir, "."+filepath.Base(target)+".previous")
	if exists {
		if err := os.Remove(backup); err != nil && !errors.Is(err, os.ErrNotExist) {
			return false, err
		}
		if err := os.Link(target, backup); err != nil {
			return false, err
		}
		defer os.Remove(backup)
	}
	if err := os.Rename(candidate.Path, target); err != nil {
		return false, err
	}
	candidate.Path = target
	needsReview, err = m.registerInstalledLocked(ctx, old, candidate)
	if err == nil {
		err = m.plugins.savePluginSource(ctx, source)
	}
	if err != nil {
		return false, m.restorePluginLocked(old, target, backup, exists, err)
	}
	m.discovery = slices.DeleteFunc(m.discovery, func(f pluginDiscoveryFailure) bool { return f.Filename == filepath.Base(target) })
	m.updates.forget(id)
	return needsReview, nil
}

func findPlugin(registrations []state.PluginRegistration, id string) *state.PluginRegistration {
	i := slices.IndexFunc(registrations, func(p state.PluginRegistration) bool { return p.Description.ID == id })
	if i < 0 {
		return nil
	}
	return &registrations[i]
}

type pluginFile struct{ path, checksum string }

// installedFile identifies a registration's executable; it is empty when the
// plugin is not installed.
func installedFile(p *state.PluginRegistration) pluginFile {
	if p == nil || p.Removed {
		return pluginFile{}
	}
	return pluginFile{p.ExecutablePath, p.Checksum}
}

// verifyInstalled checks that a plugin's file is still the registered one. An
// owner may replace it before rescanning, and that copy is not ocman's to
// delete. A missing file is os.ErrNotExist.
func verifyInstalled(p state.PluginRegistration) error {
	info, err := os.Lstat(p.ExecutablePath)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return errPluginConflict
	}
	f, err := os.Open(p.ExecutablePath)
	if err != nil {
		return err
	}
	defer f.Close()
	hash := sha256.New()
	if _, err := io.Copy(hash, f); err != nil {
		return err
	}
	if hex.EncodeToString(hash.Sum(nil)) != p.Checksum {
		return errPluginConflict
	}
	return nil
}

func (m *Module) registerInstalledLocked(ctx context.Context, old *state.PluginRegistration, candidate plugins.Discovery) (needsReview bool, err error) {
	id := candidate.Description.ID
	m.toolConfirmations.revoke(id)
	m.stopOnePluginLocked(id)
	if err := m.store.DiscoverPlugin(ctx, candidate.Description, candidate.Path, candidate.Checksum, nil); err != nil {
		return false, err
	}
	delete(m.pending, id)
	p, err := m.store.GetPlugin(ctx, id)
	if err != nil {
		return false, err
	}
	if old != nil && old.Enabled {
		if grants, ok := carriedGrants(*old, p.Description); ok {
			// Settings the new version dropped must not block it.
			current := pluginManagementInput{Values: map[string]json.RawMessage{}}
			for _, setting := range p.Description.Settings {
				if value, exists := p.Configuration.Values[setting.Key]; exists && !setting.Secret {
					current.Values[setting.Key] = value
				}
			}
			if values, err := validatePluginConfiguration(p, current); err == nil {
				if err := m.store.SetPluginConfiguration(ctx, id, values, nil); err != nil {
					return false, err
				}
				if err := m.store.SetPluginEnabled(ctx, id, true, grants); err != nil {
					return false, err
				}
				if err := m.restartPluginLocked(ctx, id); err != nil {
					return false, errors.Join(plugininstall.Error("The new version did not start."), err)
				}
				return false, m.store.MarkPluginConfigurationWorking(ctx, id)
			}
		}
		// The review must not find an approval left over from this version.
		if err := m.store.SetPluginEnabled(ctx, id, false, nil); err != nil {
			return false, err
		}
	}
	if err := m.store.SetPluginHealth(ctx, id, state.PluginHealth{Status: "disabled"}); err != nil {
		return false, err
	}
	return true, nil
}

// carriedGrants returns the approvals an update keeps. It reports false when
// the new version requests a grant or scope the user has never been asked for;
// a grant they revoked stays revoked.
func carriedGrants(old state.PluginRegistration, next plugins.Description) ([]string, bool) {
	if old.Description.Scope != next.Scope {
		return nil, false
	}
	grants := []string{}
	for _, grant := range next.RequestedGrants {
		if !slices.Contains(old.Description.RequestedGrants, grant) {
			return nil, false
		}
		if slices.Contains(old.Grants, grant) {
			grants = append(grants, grant)
		}
	}
	return grants, true
}

// restorePluginLocked puts the previous executable and registration back after
// cause. It ignores request and shutdown cancellation: a half-replaced plugin
// must not survive either.
func (m *Module) restorePluginLocked(old *state.PluginRegistration, target, backup string, exists bool, cause error) error {
	ctx, cancel := context.WithTimeout(context.Background(), 2*m.managementReadyTimeout())
	defer cancel()
	failed := errors.Join(plugininstall.Error("The new version did not install, and the previous one could not be restored. Rescan plugins and review it."), cause)
	if !exists {
		if err := os.Remove(target); err != nil {
			return errors.Join(failed, err)
		}
		if old != nil {
			return errors.Join(cause, m.store.RemovePlugin(ctx, old.Description.ID))
		}
		return cause
	}
	id := old.Description.ID
	m.stopOnePluginLocked(id)
	if err := os.Rename(backup, target); err != nil {
		return errors.Join(failed, err)
	}
	err := m.store.DiscoverPlugin(ctx, old.Description, target, old.Checksum, old.Instances)
	if err == nil {
		err = m.store.SetPluginConfiguration(ctx, id, old.Configuration.Values, nil)
	}
	if err == nil && old.Enabled {
		err = m.store.SetPluginEnabled(ctx, id, true, old.Grants)
	}
	if err != nil {
		return errors.Join(failed, err)
	}
	if old.Enabled {
		// Clear the failed version's health, which would block the next start.
		if err := m.store.SetPluginHealth(ctx, id, state.PluginHealth{Status: "starting"}); err != nil {
			return errors.Join(failed, err)
		}
		if err := m.restartPluginLocked(ctx, id); err != nil {
			log.WithError(err).WithField("plugin_id", id).Warn("restored plugin did not start")
		}
	}
	return errors.Join(plugininstall.Error("The update failed. The previous version was restored."), cause)
}

// removePluginExecutable verifies the registered file before deleting it.
// A missing executable is already removed.
func removePluginExecutable(p state.PluginRegistration) error {
	dir, err := plugins.DiscoveryDirectory()
	if err != nil {
		return err
	}
	if p.Health.Status == "conflict" || filepath.Dir(p.ExecutablePath) != dir {
		return errPluginConflict
	}
	err = verifyInstalled(p)
	if err == nil {
		err = os.Remove(p.ExecutablePath)
	}
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

func (m *Module) clearPluginSource(ctx context.Context, id string) error {
	m.updates.forget(id)
	return m.plugins.deletePluginSource(ctx, id)
}

// uninstallPluginLocked keeps settings and data for a future reinstall.
func (m *Module) uninstallPluginLocked(ctx context.Context, p state.PluginRegistration) error {
	if p.Enabled || p.Removed {
		return errPluginConflict
	}
	if err := removePluginExecutable(p); err != nil {
		return err
	}
	if err := m.store.RemovePlugin(ctx, p.Description.ID); err != nil {
		return err
	}
	return m.clearPluginSource(ctx, p.Description.ID)
}

func (m *Module) deletePluginLocked(ctx context.Context, p state.PluginRegistration) error {
	id := p.Description.ID
	executable := p
	if pending, ok := m.pending[id]; ok {
		// The new version a rescan found is what is on disk now.
		executable.ExecutablePath, executable.Checksum = pending.path, pending.Checksum
	}
	if err := removePluginExecutable(executable); err != nil {
		return err
	}
	delete(m.pending, id)
	m.toolConfirmations.revoke(id)
	m.stopOnePluginLocked(id)
	delete(m.stderr, id)
	if err := m.store.RemovePlugin(ctx, id); err != nil {
		return err
	}
	if err := m.clearPluginSource(ctx, id); err != nil {
		return err
	}
	return m.store.DeletePluginPermanently(ctx, id)
}

// pluginUpdate is an installed source and what its repository offers now.
type pluginUpdate struct {
	pluginSource
	// Modified means the executable was replaced since ocman installed it.
	Modified  bool   `json:"modified,omitempty"`
	Latest    string `json:"latest,omitempty"`
	Available bool   `json:"available"`
	Error     string `json:"error,omitempty"`
	CheckedAt int64  `json:"checkedAt"` // unix milliseconds
}

type updateCheck struct {
	latest plugininstall.Latest
	err    string
	at     time.Time
}

type updateChecks struct {
	// reading lets simultaneous reads share one check of each repository.
	reading chan struct{}

	mu     sync.Mutex
	checks map[string]updateCheck // by plugin ID
}

func (u *updateChecks) forget(id string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	delete(u.checks, id)
}

func (u *updateChecks) get(id string) (updateCheck, bool) {
	u.mu.Lock()
	defer u.mu.Unlock()
	check, ok := u.checks[id]
	return check, ok && time.Since(check.at) < updateCheckAge
}

func (u *updateChecks) set(id string, check updateCheck) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.checks == nil {
		u.checks = map[string]updateCheck{}
	}
	u.checks[id] = check
}

// pluginUpdates asks each source for its latest revision. Answers are reused
// for an hour unless force is set, so opening Settings stays cheap. A local
// checkout is cheap to ask and changes often, so its answer is never reused.
func (m *Module) pluginUpdates(ctx context.Context, force bool) ([]pluginUpdate, error) {
	sources, err := m.plugins.pluginSources(ctx)
	if err != nil {
		return nil, err
	}
	registrations, err := m.store.ListPlugins(ctx)
	if err != nil {
		return nil, err
	}
	installed := map[string]string{}
	for _, p := range registrations {
		if !p.Removed {
			installed[p.Description.ID] = p.Checksum
		}
	}
	if !force {
		select {
		case m.updates.reading <- struct{}{}:
			defer func() { <-m.updates.reading }()
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	sources = slices.DeleteFunc(sources, func(s pluginSource) bool { return installed[s.PluginID] == "" })
	out := make([]pluginUpdate, len(sources))
	slots := make(chan struct{}, 4)
	var wg sync.WaitGroup
	for i, source := range sources {
		wg.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			check, fresh := m.updates.get(source.PluginID)
			if force || !fresh || source.Method == plugininstall.MethodCheckout {
				check = m.checkPluginUpdate(ctx, source)
				// A closed tab says nothing about the source.
				if ctx.Err() == nil {
					m.updates.set(source.PluginID, check)
				}
			}
			modified := installed[source.PluginID] != source.Checksum
			out[i] = pluginUpdate{
				pluginSource: source, Modified: modified, Latest: check.latest.Version, Error: check.err, CheckedAt: check.at.UnixMilli(),
				Available: check.err == "" && !modified && check.latest.Newer(source.Version, source.Commit),
			}
		})
	}
	wg.Wait()
	return out, nil
}

func (m *Module) checkPluginUpdate(ctx context.Context, source pluginSource) updateCheck {
	ctx, cancel := context.WithTimeout(ctx, updateCheckTimeout)
	defer cancel()
	check := updateCheck{at: time.Now()}
	repository, err := plugininstall.ParseSource(source.URL)
	if err == nil {
		check.latest, err = m.installer.Latest(ctx, repository)
	}
	if err != nil {
		check.err = installMessage(err)
	}
	return check
}
