package local

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/hostsvc"
	"github.com/ocman/ocman/internal/platformconnections"
	"github.com/ocman/ocman/internal/state/statetest"
)

// adapterBins puts an adapter of the given version on PATH with a pnpm that
// owns it. The fake pnpm's `add -g` replaces the adapter like the real one.
func adapterBins(t *testing.T, version string) string {
	t.Helper()
	dir := setupBins(t, "v22.0.0")
	t.Setenv("PNPM_HOME", "")
	setAdapterProblem(nil)
	t.Cleanup(func() { setAdapterProblem(nil) })
	writeSetupBin(t, dir, "codex", "echo codex-cli 0.180.0")
	writeSetupBin(t, dir, "codex-acp", "echo "+adapterName+" "+version)
	writePnpm(t, dir, version, "printf '#!/bin/sh\\necho "+adapterPackage+" "+adapterVersion+"\\n' > \"$PNPM_HOME/codex-acp\"")
	return dir
}

func writePnpm(t *testing.T, dir, listed, add string) {
	t.Helper()
	writeSetupBin(t, dir, "pnpm", `echo "$*" >> '`+dir+`/calls'
case "$1" in
ls) echo '[{"dependencies":{"`+adapterName+`":{"version":"`+listed+`"}}}]' ;;
bin) echo "$PNPM_HOME" ;;
add) `+add+` ;;
esac`)
}

// upgradeCodexAdapter runs an upgrade and waits for it.
func upgradeCodexAdapter() {
	if beginAdapterUpgrade() {
		runAdapterUpgrade()
	}
}

// codexHost has one Codex connection, enabled or not.
func codexHost(t *testing.T, enabled bool) *Host {
	t.Helper()
	store := platformconnections.New(statetest.Open(t, platformconnections.Schema))
	if _, err := store.Initialize(t.Context(), platformconnections.Seed{ExistingInstallation: true, DefaultKind: "codex", Connections: []platformconnections.Input{
		{Kind: "codex", Name: "Codex", Configuration: "existing", Directory: t.TempDir(), Enabled: enabled},
	}}); err != nil {
		t.Fatal(err)
	}
	return New(Deps{ConnectionStore: store})
}

func pnpmCalls(t *testing.T, dir string) string {
	t.Helper()
	calls, err := os.ReadFile(filepath.Join(dir, "calls"))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return string(calls)
}

func versionCheck(t *testing.T) *hostsvc.DoctorCheck {
	t.Helper()
	checks := New(Deps{PlatformEnabled: func(id string) bool { return id == "codex" }}).Doctor(t.Context())
	for _, c := range checks {
		if c.ID == "codex-acp-version" {
			if c.OK || c.Required || c.Hint == "" {
				t.Fatalf("an old adapter must warn without blocking ocman: %+v", c)
			}
			return &c
		}
	}
	return nil
}

func TestUpgradeReplacesOutdatedPnpmAdapter(t *testing.T) {
	dir := adapterBins(t, "2.5.0")
	upgradeCodexAdapter()
	if _, version, outdated := installedAdapter(t.Context()); version != adapterVersion || outdated {
		t.Fatalf("adapter version after upgrade = %q", version)
	}
	if calls := pnpmCalls(t, dir); !strings.HasSuffix(calls, "add -g "+adapterPackage+"\n") {
		t.Fatalf("pnpm calls = %q", calls)
	}
	if c := versionCheck(t); c != nil {
		t.Fatalf("doctor warns after an upgrade: %+v", c)
	}
}

func TestUpgradeLeavesAdapterAlone(t *testing.T) {
	for name, version := range map[string]string{"current": adapterVersion, "newer": "3.0.0", "newer patch": "2.18.1", "prerelease": "2.5.0-beta.1", "unknown": "adapter"} {
		t.Run(name, func(t *testing.T) {
			dir := adapterBins(t, version)
			upgradeCodexAdapter()
			if calls := pnpmCalls(t, dir); calls != "" {
				t.Fatalf("ran pnpm for version %s: %s", version, calls)
			}
			if c := versionCheck(t); c != nil {
				t.Fatalf("doctor = %+v", c)
			}
		})
	}
	t.Run("missing", func(t *testing.T) {
		dir := adapterBins(t, "2.5.0")
		if err := os.Remove(filepath.Join(dir, "codex-acp")); err != nil {
			t.Fatal(err)
		}
		upgradeCodexAdapter()
		if calls := pnpmCalls(t, dir); calls != "" {
			t.Fatalf("a first install needs a click: %s", calls)
		}
	})
	t.Run("installation running", func(t *testing.T) {
		dir := adapterBins(t, "2.5.0")
		setupInstallMu.Lock()
		codexHost(t, true).UpgradeCodexAdapter(t.Context())
		pending := adapterUpgrading.Load()
		setupInstallMu.Unlock()
		if pending {
			t.Fatal("reported an upgrade that does not run")
		}
		if calls := pnpmCalls(t, dir); calls != "" {
			t.Fatalf("ran beside another installation: %s", calls)
		}
	})
}

func TestUpgradeFailureKeepsAdapterAndWarns(t *testing.T) {
	for name, tc := range map[string]struct {
		prepare func(t *testing.T, dir string)
		detail  string
		hint    string
	}{
		"offline": {func(t *testing.T, dir string) { writePnpm(t, dir, "2.5.0", "echo 'registry unreachable'; exit 1") },
			"registry unreachable", "pnpm add -g " + adapterPackage},
		"unchanged": {func(t *testing.T, dir string) { writePnpm(t, dir, "2.5.0", "exit 0") },
			"did not change", "pnpm add -g " + adapterPackage},
		"no pnpm": {func(t *testing.T, dir string) { _ = os.Remove(filepath.Join(dir, "pnpm")) },
			"pnpm is not on", "pnpm add -g " + adapterPackage},
		"pnpm broken": {func(t *testing.T, dir string) {
			writeSetupBin(t, dir, "pnpm", "echo 'no global directory' >&2; exit 1")
		},
			"no global directory", "pnpm add -g " + adapterPackage},
		"unreadable list": {func(t *testing.T, dir string) { writeSetupBin(t, dir, "pnpm", "echo oops") },
			"package list", "pnpm add -g " + adapterPackage},
		"not listed": {func(t *testing.T, dir string) { writePnpm(t, dir, "link:../codex-acp", "exit 0") },
			"not installed with pnpm", "the way you installed it"},
		"other directory": {func(t *testing.T, _ string) { t.Setenv("PNPM_HOME", t.TempDir()) },
			"not installed with pnpm", "the way you installed it"},
		"old Codex": {func(t *testing.T, dir string) { writeSetupBin(t, dir, "codex", "echo codex-cli 0.165.9") },
			"Codex CLI 0.166.0 or newer", "Update the Codex CLI"},
		"minimum prerelease Codex": {func(t *testing.T, dir string) { writeSetupBin(t, dir, "codex", "echo codex-cli 0.166.0-alpha.1") },
			"Codex CLI 0.166.0 or newer", "Update the Codex CLI"},
		"no Codex": {func(t *testing.T, dir string) { _ = os.Remove(filepath.Join(dir, "codex")) },
			"version of the Codex CLI could not be read", "restart Ocman"},
		"unreadable Codex": {func(t *testing.T, dir string) { writeSetupBin(t, dir, "codex", "echo nightly") },
			"version of the Codex CLI could not be read", "restart Ocman"},
	} {
		t.Run(name, func(t *testing.T) {
			dir := adapterBins(t, "2.5.0")
			tc.prepare(t, dir)
			upgradeCodexAdapter()
			if strings.Contains(name, "Codex") && strings.Contains(pnpmCalls(t, dir), "add -g") {
				t.Fatal("replaced the adapter without a supported Codex CLI")
			}
			if _, version, _ := installedAdapter(t.Context()); version != "2.5.0" {
				t.Fatalf("adapter version = %q", version)
			}
			c := versionCheck(t)
			if c == nil || !strings.Contains(c.Detail, tc.detail) || !strings.Contains(c.Detail, "2.5.0") || !strings.Contains(c.Hint, tc.hint) {
				t.Fatalf("doctor = %+v", c)
			}
			// Upgrading by hand clears the warning on the next check.
			writeSetupBin(t, dir, "codex-acp", "echo "+adapterVersion)
			if c := versionCheck(t); c != nil {
				t.Fatalf("doctor still warns: %+v", c)
			}
		})
	}
}

func TestUpgradeNeedsEnabledCodexConnection(t *testing.T) {
	for name, enabled := range map[string]bool{"enabled": true, "disabled": false} {
		t.Run(name, func(t *testing.T) {
			dir := adapterBins(t, "2.5.0")
			codexHost(t, enabled).UpgradeCodexAdapter(t.Context())
			if !enabled {
				time.Sleep(200 * time.Millisecond)
				if calls := pnpmCalls(t, dir); calls != "" {
					t.Fatalf("upgraded without a Codex connection: %s", calls)
				}
				return
			}
			deadline := time.Now().Add(20 * time.Second)
			for !strings.Contains(pnpmCalls(t, dir), "add -g") {
				if time.Now().After(deadline) {
					t.Fatal("adapter was not upgraded")
				}
				time.Sleep(20 * time.Millisecond)
			}
			setupInstallMu.Lock() // wait for it to finish
			defer setupInstallMu.Unlock()
			if _, version, _ := installedAdapter(t.Context()); version != adapterVersion {
				t.Fatalf("adapter version = %q", version)
			}
		})
	}
}

func TestUpgradeAcceptsNewerCodexPrerelease(t *testing.T) {
	dir := adapterBins(t, "2.5.0")
	writeSetupBin(t, dir, "codex", "echo codex-cli 0.181.0-alpha.1")
	upgradeCodexAdapter()
	if _, version, _ := installedAdapter(t.Context()); version != adapterVersion {
		t.Fatalf("adapter version = %q", version)
	}
}

func TestDoctorReportsScheduledUpgrade(t *testing.T) {
	dir := adapterBins(t, "2.5.0")
	finish := filepath.Join(dir, "finish")
	writePnpm(t, dir, "2.5.0", "while [ ! -e '"+finish+"' ]; do /bin/sleep 0.02; done; echo 'registry unreachable'; exit 1")
	h := codexHost(t, true)
	find := func() *hostsvc.DoctorCheck {
		for _, c := range h.Doctor(t.Context()) {
			if c.ID == "codex-acp-version" {
				return &c
			}
		}
		return nil
	}
	h.UpgradeCodexAdapter(t.Context())
	release := func() {
		_ = os.WriteFile(finish, nil, 0o600)
		setupInstallMu.Lock() // held until the upgrade ends
		defer setupInstallMu.Unlock()
	}
	defer release()
	// The first read after startup must already say that more follows.
	if c := find(); c == nil || !c.OK || !c.Pending {
		t.Fatalf("while upgrading: %+v", c)
	}
	release()
	if c := find(); c == nil || c.OK || c.Pending || !strings.Contains(c.Detail, "registry unreachable") {
		t.Fatalf("after the upgrade failed: %+v", c)
	}
}
