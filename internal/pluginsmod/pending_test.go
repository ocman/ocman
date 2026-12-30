package pluginsmod

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ocman/ocman/internal/remote"
	"github.com/ocman/ocman/internal/testutil"
	plugins "github.com/ocman/ocman/sdk/protocol"
)

// replace swaps the installed executable by hand, as a rebuild does.
func (f *installFixture) replace(script string) {
	f.Helper()
	next := filepath.Join(f.dir, ".next")
	testutil.WriteScript(f.T, next, script)
	if err := os.Rename(next, filepath.Join(f.dir, "ocman-plugin-example")); err != nil {
		f.Fatal(err)
	}
}

func (f *installFixture) rescan() ownedPlugin {
	f.Helper()
	var catalog []ownedPlugin
	if err := f.operate("rescan", false, nil, &catalog); err != nil || len(catalog) != 1 {
		f.Fatalf("rescan: %+v %v", catalog, err)
	}
	return catalog[0]
}

func (f *installFixture) manage(action string, input remote.PluginInput) error {
	_, err := f.m.manageLocalPlugin(f.Context(), installID, action, false, input)
	return err
}

func newRunningPlugin(t *testing.T, v pluginVersion) (*installFixture, *plugins.Process) {
	f := newInstallFixture(t)
	f.publish(v)
	f.install()
	f.enable()
	process := f.m.Process(installID)
	if process == nil {
		t.Fatal("plugin is not running")
	}
	return f, process
}

func (f *installFixture) requireRunning(process *plugins.Process) {
	f.Helper()
	if p := f.plugin(); !p.Enabled || f.m.Process(installID) != process || process.Health().Status != "ready" {
		f.Fatalf("rescan stopped the plugin: %+v", p)
	}
}

func TestRescanKeepsPluginRunningUntilNewVersionIsInstalled(t *testing.T) {
	grants := []string{"context.owner"}
	f, process := newRunningPlugin(t, pluginVersion{version: "v1", grants: grants})
	f.replace(pluginVersion{version: "v2", grants: grants}.script(t))
	found := f.rescan()
	f.requireRunning(process)
	if found.Description.Version != "v1" || found.Pending == nil || found.Pending.Description.Version != "v2" || found.OwnerID != "local" {
		t.Fatalf("rescan = %+v", found)
	}
	// The old executable is gone, so nothing may restart it.
	for _, action := range []string{"restart", "retry", "configuration"} {
		if err := f.manage(action, remote.PluginInput{}); !errors.Is(err, errPluginConflict) {
			t.Fatalf("%s = %v", action, err)
		}
	}
	if status := f.install(); status.Status != "failed" || !strings.Contains(status.Error, "waiting") {
		t.Fatalf("repository install = %+v", status)
	}
	for _, approval := range []string{"", found.Approval} {
		if err := f.manage("install-new", remote.PluginInput{Approval: approval}); !errors.Is(err, errPluginConflict) {
			t.Fatalf("unreviewed install = %v", err)
		}
	}
	f.requireRunning(process)
	if err := f.manage("install-new", remote.PluginInput{Approval: found.Pending.Approval}); err != nil {
		t.Fatal(err)
	}
	if p := f.plugin(); !p.Enabled || p.Description.Version != "v2" || p.Health.Status != "ready" || !slices.Equal(p.Grants, grants) {
		t.Fatalf("installed = %+v", p)
	}
	if again := f.rescan(); again.Pending != nil || !again.Enabled {
		t.Fatalf("after install = %+v", again)
	}
	if err := f.manage("install-new", remote.PluginInput{Approval: found.Pending.Approval}); !errors.Is(err, errPluginConflict) {
		t.Fatalf("repeated install = %v", err)
	}
}

func TestInstallNewRefusesFileChangedAfterReview(t *testing.T) {
	f, process := newRunningPlugin(t, pluginVersion{version: "v1"})
	f.replace(pluginVersion{version: "v2"}.script(t))
	found := f.rescan()
	f.replace(pluginVersion{version: "v3"}.script(t))
	if err := f.manage("install-new", remote.PluginInput{Approval: found.Pending.Approval}); !errors.Is(err, errPluginConflict) {
		t.Fatalf("install = %v", err)
	}
	f.requireRunning(process)
}

func TestInstallNewWithNewGrantWaitsForReview(t *testing.T) {
	f, process := newRunningPlugin(t, pluginVersion{version: "v1"})
	f.replace(pluginVersion{version: "v2", grants: []string{"context.owner"}}.script(t))
	found := f.rescan()
	f.requireRunning(process)
	if err := f.manage("install-new", remote.PluginInput{Approval: found.Pending.Approval}); err != nil {
		t.Fatal(err)
	}
	if p := f.plugin(); p.Enabled || p.CanReenable || len(p.Grants) != 0 || f.m.Running() != 0 {
		t.Fatalf("ran with an unreviewed grant: %+v", p)
	}
}

func TestDisableAdoptsNewVersionForReview(t *testing.T) {
	f, _ := newRunningPlugin(t, pluginVersion{version: "v1"})
	f.replace(pluginVersion{version: "v2"}.script(t))
	f.rescan()
	if err := f.manage("disable", remote.PluginInput{}); err != nil {
		t.Fatal(err)
	}
	if p := f.plugin(); p.Enabled || p.CanReenable || p.Description.Version != "v2" || p.Health.Status != "disabled" {
		t.Fatalf("disabled = %+v", p)
	}
	f.enable()
}

func TestGrantChangesWithNewVersionFound(t *testing.T) {
	grants := []string{"context.owner", "context.session"}
	f, process := newRunningPlugin(t, pluginVersion{version: "v1", grants: grants})
	if err := f.m.store.SetPluginGrants(t.Context(), installID, grants[:1]); err != nil {
		t.Fatal(err)
	}
	f.replace(pluginVersion{version: "v2", grants: grants}.script(t))
	f.rescan()
	// Granting more would only stop the plugin; revoking must always work.
	if err := f.manage("grants", remote.PluginInput{Grants: &grants}); !errors.Is(err, errPluginConflict) {
		t.Fatalf("grant = %v", err)
	}
	f.requireRunning(process)
	_ = f.manage("grants", remote.PluginInput{Grants: &[]string{}})
	if p := f.plugin(); len(p.Grants) != 0 || f.m.Running() != 0 {
		t.Fatalf("revoked = %+v", p)
	}
}

func TestRescanKeepsPluginThatFailsToDescribe(t *testing.T) {
	// The approved file itself: describe can fail on a loaded machine.
	t.Run("same file", func(t *testing.T) {
		f, _ := newRunningPlugin(t, pluginVersion{version: "v1"})
		flag := filepath.Join(t.TempDir(), "fail")
		script := strings.Replace(pluginVersion{version: "v2"}.script(t), "#!/bin/sh\n", "#!/bin/sh\n[ -e "+flag+" ] && exit 1\n", 1)
		f.replace(script)
		if err := f.manage("install-new", remote.PluginInput{Approval: f.rescan().Pending.Approval}); err != nil {
			t.Fatal(err)
		}
		process := f.m.Process(installID)
		if err := os.WriteFile(flag, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if found := f.rescan(); found.Pending != nil || found.Removed {
			t.Fatalf("rescan = %+v", found)
		}
		f.requireRunning(process)
		if len(f.m.discovery) != 1 {
			t.Fatalf("discovery = %+v", f.m.discovery)
		}
	})
	t.Run("broken build", func(t *testing.T) {
		f, process := newRunningPlugin(t, pluginVersion{version: "v1"})
		f.replace("#!/bin/sh\nexit 1\n")
		if found := f.rescan(); found.Pending != nil {
			t.Fatalf("rescan = %+v", found)
		}
		f.requireRunning(process)
	})
}

// A client that leaves after the scan must not stop every plugin.
func TestCancelledRescanKeepsPluginsRunning(t *testing.T) {
	f, process := newRunningPlugin(t, pluginVersion{version: "v1"})
	catalog, err := plugins.Scan(t.Context(), f.dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	previous, err := f.m.store.ListPlugins(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	f.m.mu.Lock()
	err = f.m.applyDiscoveryLocked(ctx, catalog, previous, nil)
	f.m.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	f.requireRunning(process)
}

func TestDeleteRemovesFoundVersion(t *testing.T) {
	f, process := newRunningPlugin(t, pluginVersion{version: "v1"})
	f.replace(pluginVersion{version: "v2"}.script(t))
	found := f.rescan()
	f.replace(pluginVersion{version: "v3"}.script(t))
	if err := f.manage("delete", remote.PluginInput{Approval: found.Approval}); !errors.Is(err, errPluginConflict) {
		t.Fatalf("deleted a file no scan has seen: %v", err)
	}
	f.requireRunning(process)
	found = f.rescan()
	if err := f.manage("delete", remote.PluginInput{Approval: found.Approval}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(f.dir, "ocman-plugin-example")); !errors.Is(err, os.ErrNotExist) || f.m.Running() != 0 {
		t.Fatalf("left behind: %v, running %d", err, f.m.Running())
	}
}

// The approved file is gone, whatever the latest scan could tell about the new
// one, so nothing may trade the running process for a launch that must fail.
func TestReplacedExecutableNeverRestartsOldVersion(t *testing.T) {
	grants := []string{"context.owner"}
	flag := filepath.Join(t.TempDir(), "fail")
	next := strings.Replace(pluginVersion{version: "v2", grants: grants}.script(t), "#!/bin/sh\n", "#!/bin/sh\n[ -e "+flag+" ] && exit 1\n", 1)
	f, process := newRunningPlugin(t, pluginVersion{version: "v1", grants: grants})
	f.replace(next)
	refuse := func(when string) {
		t.Helper()
		for action, input := range map[string]remote.PluginInput{
			"restart": {}, "retry": {}, "configuration": {}, "enable": {Approval: f.plugin().Approval, Grants: &grants},
		} {
			if err := f.manage(action, input); !errors.Is(err, errPluginConflict) {
				t.Fatalf("%s: %s = %v", when, action, err)
			}
		}
		if err := f.manage("grants", remote.PluginInput{Grants: &grants}); err != nil {
			t.Fatalf("%s: unchanged grants = %v", when, err)
		}
		f.requireRunning(process)
	}
	refuse("before a scan")
	found := f.rescan()
	refuse("found")
	if err := os.WriteFile(flag, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	again := f.rescan()
	refuse("after a failed scan")
	if again.Pending == nil || again.Pending.Approval != found.Pending.Approval {
		t.Fatalf("a failed scan forgot the reviewed version: %+v", again.Pending)
	}
	f.replace("#!/bin/sh\nexit 1\n")
	if broken := f.rescan(); broken.Pending != nil {
		t.Fatalf("offered another file: %+v", broken.Pending)
	}
	refuse("broken replacement")
}
