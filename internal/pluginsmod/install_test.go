package pluginsmod

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/module/moduletest"
	"github.com/ocman/ocman/internal/plugininstall"
	"github.com/ocman/ocman/internal/plugininstall/installtest"
	"github.com/ocman/ocman/internal/remote"
	"github.com/ocman/ocman/internal/state"
	"github.com/ocman/ocman/internal/state/statetest"
	plugins "github.com/ocman/ocman/sdk/protocol"
)

const (
	installID    = "org.example.plugin"
	installAsset = "ocman-plugin-example-testos-testarch"
)

type installFixture struct {
	*testing.T
	m    *Module
	repo *installtest.Repository
	dir  string
}

func newInstallFixture(t *testing.T) *installFixture {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("OCMAN_PLUGIN_DIR", dir)
	repo := installtest.New(t)
	m := bound(NewModule(Deps{Store: statetest.Open(t, Schema), Installer: repo.Installer}), t.Context())
	t.Cleanup(m.Stop)
	return &installFixture{t, m, repo, dir}
}

type pluginVersion struct {
	version   string
	id        string
	grants    []string // requested by the executable
	disclosed []string // listed in the manifest; defaults to grants
	settings  []plugins.Setting
	broken    bool // describes itself, but fails to serve
}

func (v pluginVersion) script(t *testing.T) string {
	if v.id == "" {
		v.id = installID
	}
	d := plugins.Description{ID: v.id, Name: "Example", Version: v.version, Protocol: plugins.Version{Major: 1}, Scope: plugins.ScopeOwner,
		MaxConcurrency: 1, RequestedGrants: v.grants, Settings: v.settings}
	hello, err := json.Marshal(plugins.Envelope{Type: plugins.TypeHello, Hello: &plugins.Hello{Mode: "$1", Token: "$OCMAN_PLUGIN_TOKEN", Description: &d}})
	if err != nil {
		t.Fatal(err)
	}
	serve := "read -r ack\nread -r shutdown\n"
	fail := ""
	if v.broken {
		fail = "[ \"$1\" = serve ] && exit 1\n"
	}
	return "#!/bin/sh\n" + fail + "IFS= read -r hello <<EOF\n" + string(hello) + "\nEOF\nprintf '%s\\n' \"$hello\"\nif [ \"$1\" = serve ]; then\n" + serve + "fi\n"
}

func (f *installFixture) publish(v pluginVersion) {
	f.Helper()
	if v.disclosed == nil {
		v.disclosed = v.grants
	}
	grants, _ := json.Marshal(append([]string{}, v.disclosed...))
	f.repo.Commit(map[string]string{"ocman-plugin.yaml": "schema: 1\nid: " + installID + "\nname: Example\ndescription: An example.\nexecutable: ocman-plugin-example\ngrants: " + string(grants) + "\n"})
	assets := map[string]string{installAsset: v.script(f.T)}
	assets["checksums.txt"] = installtest.Checksums(assets)
	f.repo.Release(v.version, assets)
}

func (f *installFixture) operate(operation string, read bool, values map[string]string, into any) *plugins.WireError {
	f.Helper()
	input := remote.PluginInput{Values: map[string]json.RawMessage{}}
	for key, value := range values {
		input.Values[key], _ = json.Marshal(value)
	}
	response := f.m.RouteOperation(f.Context(), "local", remote.PluginRequest{Operation: operation, Read: read, Input: input})
	if response.Error == nil && into != nil {
		if err := json.Unmarshal(response.Value, into); err != nil {
			f.Fatal(err)
		}
	}
	return response.Error
}

func (f *installFixture) preview() plugininstall.Plan {
	f.Helper()
	var preview struct {
		Plan  *plugininstall.Plan
		Error string
	}
	if err := f.operate("install/preview", false, map[string]string{"source": "example/plugin", "review": ""}, &preview); err != nil || preview.Plan == nil {
		f.Fatalf("preview: %v %q", err, preview.Error)
	}
	return *preview.Plan
}

func (f *installFixture) installReviewed(review string) installStatus {
	f.Helper()
	if err := f.operate("install", false, map[string]string{"source": "example/plugin", "review": review}, nil); err != nil {
		f.Fatal(err)
	}
	return f.wait()
}

func (f *installFixture) wait() installStatus {
	f.Helper()
	for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		var status installStatus
		if err := f.operate("install", true, nil, &status); err != nil {
			f.Fatal(err)
		}
		if status.Status != "running" {
			return status
		}
	}
	f.Fatal("installation did not finish")
	return installStatus{}
}

func (f *installFixture) install() installStatus {
	f.Helper()
	return f.installReviewed(f.preview().Review)
}

func (f *installFixture) plugin() state.PluginRegistration {
	f.Helper()
	p, err := f.m.store.GetPlugin(f.Context(), installID)
	if err != nil {
		f.Fatal(err)
	}
	return p
}

func (f *installFixture) enable() {
	f.Helper()
	p := f.plugin()
	if _, err := f.m.manageLocalPlugin(f.Context(), installID, "enable", false, remote.PluginInput{Approval: p.Approval, Grants: &p.Description.RequestedGrants}); err != nil {
		f.Fatal(err)
	}
}

func (f *installFixture) updates() pluginUpdate {
	f.Helper()
	var updates []pluginUpdate
	if err := f.operate("updates", false, nil, &updates); err != nil || len(updates) != 1 {
		f.Fatalf("updates: %+v %v", updates, err)
	}
	return updates[0]
}

// leftovers lists files other than the installed plugin.
func (f *installFixture) leftovers() []string {
	f.Helper()
	entries, err := os.ReadDir(f.dir)
	if err != nil {
		f.Fatal(err)
	}
	names := []string{}
	for _, entry := range entries {
		if entry.Name() != "ocman-plugin-example" {
			names = append(names, entry.Name())
		}
	}
	return names
}

func TestInstallThenUpdateKeepsApproval(t *testing.T) {
	f := newInstallFixture(t)
	f.publish(pluginVersion{version: "v1", grants: []string{"context.owner"}})
	status := f.install()
	if status.Status != "done" || !status.NeedsReview || status.PluginID != installID {
		t.Fatalf("install = %+v", status)
	}
	if p := f.plugin(); p.Enabled || len(p.Grants) != 0 || p.Health.Status != "disabled" || f.m.Running() != 0 {
		t.Fatalf("a new plugin must wait for approval: %+v", p)
	}
	f.enable()
	if u := f.updates(); u.Available || u.Version != "v1" || u.Method != plugininstall.MethodRelease {
		t.Fatalf("update after install = %+v", u)
	}

	f.publish(pluginVersion{version: "v2", grants: []string{"context.owner"}})
	var cached []pluginUpdate
	if err := f.operate("updates", true, nil, &cached); err != nil || cached[0].Available {
		t.Fatalf("a read reuses the last check: %+v %v", cached, err)
	}
	if u := f.updates(); !u.Available || u.Latest != "v2" {
		t.Fatalf("update = %+v", u)
	}
	if status := f.install(); status.Status != "done" || status.NeedsReview {
		t.Fatalf("update = %+v", status)
	}
	p := f.plugin()
	if !p.Enabled || p.Description.Version != "v2" || !slices.Equal(p.Grants, []string{"context.owner"}) || p.Health.Status != "ready" {
		t.Fatalf("updated plugin = %+v", p)
	}
	if u := f.updates(); u.Available || u.Version != "v2" {
		t.Fatalf("update after updating = %+v", u)
	}
	if left := f.leftovers(); len(left) != 0 {
		t.Fatalf("left behind %v", left)
	}
	// A normal rescan accepts the installed file as the approved one.
	if _, err := f.m.RescanPlugins(t.Context()); err != nil || !f.plugin().Enabled {
		t.Fatalf("rescan revoked the update: %v", err)
	}
}

func TestUpdateWithNewGrantNeedsReview(t *testing.T) {
	f := newInstallFixture(t)
	f.publish(pluginVersion{version: "v1", grants: []string{"context.owner"}})
	f.install()
	f.enable()
	f.publish(pluginVersion{version: "v2", grants: []string{"context.owner", "context.session"}})
	if status := f.install(); status.Status != "done" || !status.NeedsReview {
		t.Fatalf("update = %+v", status)
	}
	if p := f.plugin(); p.Enabled || len(p.Grants) != 0 || p.CanReenable || f.m.Running() != 0 {
		t.Fatalf("ran with an unreviewed grant: %+v", p)
	}
}

func TestUpdateKeepsRevokedGrantRevoked(t *testing.T) {
	f := newInstallFixture(t)
	grants := []string{"context.owner", "context.session"}
	f.publish(pluginVersion{version: "v1", grants: grants})
	f.install()
	f.enable()
	if _, err := f.m.manageLocalPlugin(t.Context(), installID, "grants", false, remote.PluginInput{Grants: &[]string{"context.owner"}}); err != nil {
		t.Fatal(err)
	}
	f.publish(pluginVersion{version: "v2", grants: grants})
	if status := f.install(); status.Status != "done" || status.NeedsReview {
		t.Fatalf("update = %+v", status)
	}
	if p := f.plugin(); !p.Enabled || !slices.Equal(p.Grants, []string{"context.owner"}) {
		t.Fatalf("grants = %v", p.Grants)
	}
}

func TestUpdateNeedingConfigurationWaitsDisabled(t *testing.T) {
	f := newInstallFixture(t)
	f.publish(pluginVersion{version: "v1", settings: []plugins.Setting{{Key: "old", Label: "Old", Type: "string", Default: json.RawMessage(`"x"`)}}})
	f.install()
	f.enable()
	// Dropping a setting is fine.
	f.publish(pluginVersion{version: "v2"})
	if status := f.install(); status.Status != "done" || status.NeedsReview {
		t.Fatalf("update = %+v", status)
	}
	f.publish(pluginVersion{version: "v3", settings: []plugins.Setting{{Key: "url", Label: "URL", Type: "string", Required: true}}})
	if status := f.install(); status.Status != "done" || !status.NeedsReview || f.plugin().Enabled {
		t.Fatalf("update = %+v", status)
	}
}

func TestFailedUpdateRestoresPreviousVersion(t *testing.T) {
	f := newInstallFixture(t)
	f.publish(pluginVersion{version: "v1", grants: []string{"context.owner"}})
	f.install()
	f.enable()
	before := f.plugin()
	f.publish(pluginVersion{version: "v2", grants: []string{"context.owner"}, broken: true})
	if status := f.install(); status.Status != "failed" || !strings.Contains(status.Error, "previous version was restored") {
		t.Fatalf("update = %+v", status)
	}
	p := f.plugin()
	if !p.Enabled || p.Checksum != before.Checksum || !slices.Equal(p.Grants, before.Grants) || p.Health.Status != "ready" {
		t.Fatalf("restored plugin = %+v", p)
	}
	if u := f.updates(); u.Version != "v1" || !u.Available {
		t.Fatalf("source after rollback = %+v", u)
	}
	if left := f.leftovers(); len(left) != 0 {
		t.Fatalf("left behind %v", left)
	}
}

func TestInstallRefusals(t *testing.T) {
	for name, tt := range map[string]struct {
		version pluginVersion
		before  func(*installFixture)
		want    string
	}{
		"undisclosed grant": {pluginVersion{version: "v1", grants: []string{"ui.app"}, disclosed: []string{}}, nil, "requests a grant its manifest does not list"},
		"different ID":      {pluginVersion{version: "v1", id: "org.example.other"}, nil, "different plugin ID"},
		"unregistered file": {pluginVersion{version: "v1"}, func(f *installFixture) {
			if err := os.WriteFile(filepath.Join(f.dir, "ocman-plugin-example"), []byte("mine"), 0o600); err != nil {
				f.Fatal(err)
			}
		}, "unregistered"},
		"file name taken": {pluginVersion{version: "v1"}, func(f *installFixture) {
			writeDiscoveryPlugin(f.T, f.dir, "ocman-plugin-example", "org.example.first", "1")
			if _, err := f.m.RescanPlugins(f.Context()); err != nil {
				f.Fatal(err)
			}
		}, "Another plugin uses the file name"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newInstallFixture(t)
			if tt.before != nil {
				tt.before(f)
			}
			before, _ := os.ReadFile(filepath.Join(f.dir, "ocman-plugin-example"))
			f.publish(tt.version)
			if status := f.install(); status.Status != "failed" || !strings.Contains(status.Error, tt.want) {
				t.Fatalf("install = %+v, want %q", status, tt.want)
			}
			after, _ := os.ReadFile(filepath.Join(f.dir, "ocman-plugin-example"))
			if string(before) != string(after) || len(f.leftovers()) != 0 {
				t.Fatalf("directory changed: %v", f.leftovers())
			}
		})
	}
}

func TestInstallRequiresTheReviewedRevision(t *testing.T) {
	f := newInstallFixture(t)
	f.publish(pluginVersion{version: "v1"})
	review := f.preview().Review
	f.publish(pluginVersion{version: "v2"})
	if status := f.installReviewed(review); status.Status != "failed" || !strings.Contains(status.Error, "changed after you reviewed") {
		t.Fatalf("install = %+v", status)
	}
	if err := f.operate("install", false, map[string]string{"source": "example/plugin", "review": ""}, nil); err == nil {
		t.Fatal("installed without a review")
	}
	f.m.installs.update(func(s *installStatus) { s.Status = "running" })
	if err := f.operate("install", false, map[string]string{"source": "example/plugin", "review": review}, nil); err == nil || err.Category != plugins.ErrorConflict {
		t.Fatalf("second installation: %v", err)
	}
}

func TestPreviewReportsSourceProblems(t *testing.T) {
	f := newInstallFixture(t)
	for source, want := range map[string]string{"file:///etc": "https repository URL", "example/plugin": "no commit"} {
		var preview struct{ Error string }
		if err := f.operate("install/preview", false, map[string]string{"source": source, "review": ""}, &preview); err != nil || !strings.Contains(preview.Error, want) {
			t.Fatalf("%s: %v %q", source, err, preview.Error)
		}
	}
}

// Installing over a hand-placed plugin links it to its source.
func TestInstallAdoptsManualPluginAndNoticesManualChange(t *testing.T) {
	f := newInstallFixture(t)
	path := writeDiscoveryPlugin(t, f.dir, "ocman-plugin-renamed", installID, "0")
	if _, err := f.m.RescanPlugins(t.Context()); err != nil {
		t.Fatal(err)
	}
	f.publish(pluginVersion{version: "v1"})
	if status := f.install(); status.Status != "done" {
		t.Fatalf("install = %+v", status)
	}
	if p := f.plugin(); p.ExecutablePath != path || p.Description.Version != "v1" {
		t.Fatalf("adopted = %+v", p)
	}
	if _, err := os.Stat(filepath.Join(f.dir, "ocman-plugin-example")); !os.IsNotExist(err) {
		t.Fatalf("installed a duplicate: %v", err)
	}
	writeDiscoveryPlugin(t, f.dir, "ocman-plugin-renamed", installID, "mine")
	if _, err := f.m.RescanPlugins(t.Context()); err != nil {
		t.Fatal(err)
	}
	f.publish(pluginVersion{version: "v2"})
	if u := f.updates(); !u.Modified || u.Available {
		t.Fatalf("update of a replaced file = %+v", u)
	}
}

func TestDeletePlugin(t *testing.T) {
	for _, scenario := range []string{"installed", "missing", "rescanned", "replaced"} {
		t.Run(scenario, func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("OCMAN_PLUGIN_DIR", dir)
			m := bound(NewModule(Deps{Store: statetest.Open(t, Schema)}), t.Context())
			t.Cleanup(m.Stop)
			f := &installFixture{T: t, m: m, dir: dir}
			path := filepath.Join(dir, "ocman-plugin-test")
			if err := os.WriteFile(path, []byte((pluginVersion{version: "1.0.0"}).script(t)), 0700); err != nil {
				t.Fatal(err)
			}
			if _, err := m.RescanPlugins(t.Context()); err != nil {
				t.Fatal(err)
			}
			if err := m.plugins.savePluginSource(t.Context(), pluginSource{PluginID: installID}); err != nil {
				t.Fatal(err)
			}
			f.enable()
			dataDir, err := m.store.PluginDataDir(t.Context(), installID)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dataDir, "private"), []byte("data"), 0600); err != nil {
				t.Fatal(err)
			}
			switch scenario {
			case "missing", "rescanned":
				if err := os.Remove(path); err != nil {
					t.Fatal(err)
				}
				if scenario == "rescanned" {
					if _, err := f.m.RescanPlugins(t.Context()); err != nil {
						t.Fatal(err)
					}
				}
			case "replaced":
				if err := os.WriteFile(path, []byte("replacement"), 0700); err != nil {
					t.Fatal(err)
				}
			}
			mux := moduletest.Mount(m)
			url := "/api/plugins/" + installID + "/delete?ownerId=local"
			if stale := moduletest.Do(mux, "POST", url, `{"approval":"stale"}`, ""); stale.Code != http.StatusConflict {
				t.Fatalf("stale confirmation: %d %s", stale.Code, stale.Body)
			}
			input := `{"approval":"` + f.plugin().Approval + `"}`
			response := moduletest.Do(mux, "POST", url, input, "")
			if scenario == "replaced" {
				if response.Code != http.StatusConflict || !f.plugin().Enabled {
					t.Fatalf("changed installation was affected: %d", response.Code)
				}
				if data, err := os.ReadFile(path); err != nil || string(data) != "replacement" {
					t.Fatalf("replacement was affected: %q, %v", data, err)
				}
				return
			}
			if response.Code != http.StatusOK {
				t.Fatalf("delete failed: %d %s", response.Code, response.Body)
			}
			if _, err := os.Stat(dataDir); !os.IsNotExist(err) {
				t.Fatalf("plugin data remains: %v", err)
			}
			if retry := moduletest.Do(mux, "POST", url, input, ""); retry.Code != http.StatusOK {
				t.Fatalf("retry failed: %d %s", retry.Code, retry.Body)
			}
			if _, err := os.Stat(path); !os.IsNotExist(err) {
				t.Fatalf("executable remains: %v", err)
			}
			registrations, err := f.m.store.ListPlugins(t.Context())
			if err != nil || len(registrations) != 0 || f.m.processes[installID] != nil {
				t.Fatalf("plugin remains: %+v, %v", registrations, err)
			}
			sources, err := f.m.plugins.pluginSources(t.Context())
			if err != nil || len(sources) != 0 {
				t.Fatalf("install source remains: %+v, %v", sources, err)
			}
		})
	}
}

func TestUninstallThenReinstall(t *testing.T) {
	f := newInstallFixture(t)
	f.publish(pluginVersion{version: "v1"})
	f.install()
	f.enable()
	uninstall := func() error {
		_, err := f.m.manageLocalPlugin(t.Context(), installID, "uninstall", false, remote.PluginInput{})
		return err
	}
	if err := uninstall(); err == nil {
		t.Fatal("uninstalled an enabled plugin")
	}
	if _, err := f.m.manageLocalPlugin(t.Context(), installID, "disable", false, remote.PluginInput{}); err != nil {
		t.Fatal(err)
	}
	if err := uninstall(); err != nil {
		t.Fatal(err)
	}
	var updates []pluginUpdate
	if err := f.operate("updates", false, nil, &updates); err != nil || len(updates) != 0 || !f.plugin().Removed {
		t.Fatalf("after uninstall: %+v %v", updates, err)
	}
	if _, err := os.Stat(f.plugin().ExecutablePath); !os.IsNotExist(err) {
		t.Fatalf("executable remains: %v", err)
	}
	if status := f.install(); status.Status != "done" || f.plugin().Removed || f.plugin().Enabled {
		t.Fatalf("reinstall = %+v", status)
	}
}

func TestInstallLogKeepsTail(t *testing.T) {
	var s installState
	if _, err := s.Write([]byte(strings.Repeat("é", maxInstallLog) + "end")); err != nil {
		t.Fatal(err)
	}
	if got := s.snapshot(""); len(got.Log) > maxInstallLog || !strings.HasSuffix(got.Log, "end") || strings.ContainsRune(got.Log, '\uFFFD') {
		t.Fatalf("log length %d", len(got.Log))
	}
}

// A release at the installed commit changes no code, but it is a new version.
func TestReleaseAtInstalledCommitIsAnUpdate(t *testing.T) {
	f := newInstallFixture(t)
	f.repo.Commit(map[string]string{
		"ocman-plugin.yaml": "schema: 1\nid: " + installID + "\nname: Example\ndescription: An example.\nexecutable: ocman-plugin-example\nbuild:\n  command: [cp, plugin.sh, ocman-plugin-example]\n",
		"plugin.sh":         pluginVersion{version: "1"}.script(t),
	})
	if status := f.install(); status.Status != "done" {
		t.Fatalf("install = %+v", status)
	}
	if u := f.updates(); u.Available || u.Method != plugininstall.MethodSource {
		t.Fatalf("update after a source install = %+v", u)
	}
	for _, tag := range []string{"v1", "v1.0.1"} {
		assets := map[string]string{installAsset: pluginVersion{version: tag}.script(t)}
		assets["checksums.txt"] = installtest.Checksums(assets)
		f.repo.Release(tag, assets)
		if u := f.updates(); !u.Available || u.Latest != tag {
			t.Fatalf("%s at the installed commit = %+v", tag, u)
		}
		if status := f.install(); status.Status != "done" {
			t.Fatalf("install = %+v", status)
		}
		if u := f.updates(); u.Available || u.Version != tag {
			t.Fatalf("update after installing %s = %+v", tag, u)
		}
	}
}

// startBlockedBuild publishes a version whose build waits, starts installing it
// and returns once it builds. Calling release lets the build finish.
func (f *installFixture) startBlockedBuild() (release func()) {
	f.Helper()
	gate := f.TempDir()
	started, open := filepath.Join(gate, "started"), filepath.Join(gate, "open")
	f.repo.Commit(map[string]string{
		"ocman-plugin.yaml": "schema: 1\nid: " + installID + "\nname: Example\ndescription: An example.\nexecutable: ocman-plugin-example\nbuild:\n  command: [sh, build.sh]\n",
		"plugin.sh":         pluginVersion{version: "v2"}.script(f.T),
		"build.sh":          "touch '" + started + "'\nwhile [ ! -e '" + open + "' ]; do sleep 0.01; done\ncp plugin.sh ocman-plugin-example\n",
	})
	f.repo.Release("v2", map[string]string{})
	if err := f.operate("install", false, map[string]string{"source": "example/plugin", "review": f.preview().Review}, nil); err != nil {
		f.Fatal(err)
	}
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		if _, err := os.Stat(started); err == nil {
			break
		}
		if time.Now().After(deadline) {
			f.Fatal("build did not start")
		}
	}
	return func() {
		if err := os.WriteFile(open, nil, 0o600); err != nil {
			f.Fatal(err)
		}
	}
}

func TestUninstallDuringUpdateStaysUninstalled(t *testing.T) {
	f := newInstallFixture(t)
	f.publish(pluginVersion{version: "v1"})
	f.install()
	release := f.startBlockedBuild()
	if _, err := f.m.manageLocalPlugin(t.Context(), installID, "uninstall", false, remote.PluginInput{}); err != nil {
		t.Fatal(err)
	}
	release()
	if status := f.wait(); status.Status != "failed" || !strings.Contains(status.Error, "changed while") {
		t.Fatalf("update = %+v", status)
	}
	if _, err := os.Stat(f.plugin().ExecutablePath); !f.plugin().Removed || !os.IsNotExist(err) {
		t.Fatalf("the update undid the uninstall: %+v, %v", f.plugin(), err)
	}
	if left := f.leftovers(); len(left) != 0 {
		t.Fatalf("left behind %v", left)
	}
}

// A file replaced since the last scan is not the one the user confirmed.
func TestUnscannedReplacementIsKept(t *testing.T) {
	f := newInstallFixture(t)
	f.publish(pluginVersion{version: "v1"})
	f.install()
	path := f.plugin().ExecutablePath
	if err := os.WriteFile(path, []byte("mine"), 0o755); err != nil {
		t.Fatal(err)
	}
	uninstall := func() error {
		_, err := f.m.manageLocalPlugin(t.Context(), installID, "uninstall", false, remote.PluginInput{})
		return err
	}
	if err := uninstall(); !errors.Is(err, errPluginConflict) {
		t.Fatalf("uninstall = %v", err)
	}
	f.publish(pluginVersion{version: "v2"})
	if status := f.install(); status.Status != "failed" || !strings.Contains(status.Error, "Rescan") {
		t.Fatalf("update = %+v", status)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "mine" || f.plugin().Removed || len(f.leftovers()) != 0 {
		t.Fatalf("replacement = %q, %v, leftovers %v", data, err, f.leftovers())
	}
	// A file that is already gone does not block uninstalling.
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := uninstall(); err != nil || !f.plugin().Removed {
		t.Fatalf("uninstall without a file = %v", err)
	}
}

// A client that looks later must find its own result, not the next one's.
func TestInstallAttemptsKeepTheirResult(t *testing.T) {
	f := newInstallFixture(t)
	f.publish(pluginVersion{version: "v1"})
	failed := f.installReviewed("outdated")
	done := f.install()
	if failed.Status != "failed" || done.Status != "done" || failed.ID == "" || failed.ID == done.ID {
		t.Fatalf("attempts = %+v, %+v", failed, done)
	}
	for id, want := range map[string]installStatus{failed.ID: failed, done.ID: done, "": done, "unknown": {ID: "unknown", Status: "idle"}} {
		var got installStatus
		if err := f.operate("install", true, map[string]string{"attempt": id}, &got); err != nil || got != want {
			t.Errorf("attempt %q = %+v, %v, want %+v", id, got, err, want)
		}
	}
	for range keptInstalls {
		f.installReviewed("outdated")
	}
	if got := f.m.installs.snapshot(failed.ID); got.Status != "idle" || len(f.m.installs.finished) != keptInstalls {
		t.Fatalf("kept %d results, oldest %+v", len(f.m.installs.finished), got)
	}
}

func TestStartReturnsTheAdmittedAttempt(t *testing.T) {
	var s installState
	first, ok := s.begin("https://example.org/one")
	if !ok {
		t.Fatal("not admitted")
	}
	if _, ok := s.begin("https://example.org/two"); ok {
		t.Fatal("admitted two at once")
	}
	s.update(func(status *installStatus) { status.Status = "done" })
	second, _ := s.begin("https://example.org/two")
	if first.Source != "https://example.org/one" || first.Status != "running" || first.ID == second.ID || s.snapshot(first.ID).Status != "done" {
		t.Fatalf("attempts = %+v, %+v", first, second)
	}
}

// A closed tab must not wait for another request's repository checks.
func TestUpdateReadStopsWaitingWhenCancelled(t *testing.T) {
	f := newInstallFixture(t)
	f.m.updates.reading <- struct{}{}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := f.m.pluginUpdates(ctx, false); !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v", err)
	}
}

func TestSimultaneousReadsShareAnUpdateCheck(t *testing.T) {
	f := newInstallFixture(t)
	f.publish(pluginVersion{version: "v1"})
	f.install()
	before := f.repo.Requests()
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			if _, err := f.m.pluginUpdates(t.Context(), false); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if got := f.repo.Requests() - before; got != 1 {
		t.Fatalf("%d release lookups, want 1", got)
	}
}

// A plugin copied into the directory by hand can be linked to its checkout and
// rebuilt from it, keeping its approval.
func TestRebuildFromLocalCheckout(t *testing.T) {
	f := newInstallFixture(t)
	executable := filepath.Join(f.dir, "ocman-plugin-example")
	if err := os.WriteFile(executable, []byte(pluginVersion{version: "hand"}.script(t)), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := f.operate("rescan", false, nil, nil); err != nil {
		t.Fatal(err)
	}
	f.enable()
	f.repo.Commit(map[string]string{
		"ocman-plugin.yaml": "schema: 1\nid: " + installID + "\nname: Example\ndescription: An example.\nexecutable: ocman-plugin-example\nbuild:\n  command: [cp, plugin.sh, ocman-plugin-example]\n",
		"plugin.sh":         pluginVersion{version: "1"}.script(t),
	})
	rebuild := func(want string) {
		t.Helper()
		var preview struct{ Plan *plugininstall.Plan }
		if err := f.operate("install/preview", false, map[string]string{"source": f.repo.Dir, "review": ""}, &preview); err != nil || preview.Plan == nil {
			t.Fatalf("preview: %v", err)
		}
		if err := f.operate("install", false, map[string]string{"source": f.repo.Dir, "review": preview.Plan.Review}, nil); err != nil {
			t.Fatal(err)
		}
		if status := f.wait(); status.Status != "done" || status.NeedsReview {
			t.Fatalf("rebuild = %+v", status)
		}
		if p := f.plugin(); !p.Enabled || p.Description.Version != want {
			t.Fatalf("rebuilt plugin = %+v, want version %s", p, want)
		}
	}
	rebuild("1")
	if u := f.updates(); u.Available || u.Method != plugininstall.MethodCheckout || u.URL != f.repo.Dir {
		t.Fatalf("after linking = %+v", u)
	}
	// Uncommitted work is built.
	if err := os.WriteFile(filepath.Join(f.repo.Dir, "plugin.sh"), []byte(pluginVersion{version: "2"}.script(t)), 0o700); err != nil {
		t.Fatal(err)
	}
	rebuild("2")
	// A new commit shows without waiting for the hourly check.
	commit := f.repo.Commit(nil)
	var cached []pluginUpdate
	if err := f.operate("updates", true, nil, &cached); err != nil || len(cached) != 1 || !cached[0].Available || cached[0].Latest != commit[:12] {
		t.Fatalf("after a commit = %+v %v", cached, err)
	}
}
