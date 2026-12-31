package local

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ocman/ocman/internal/testutil"
)

func setupBins(t *testing.T, version string) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	t.Setenv("CODEX_PATH", "")
	for name, script := range map[string]string{"codex": "echo codex-cli 0.180.0", "node": "echo " + version, "pnpm": "exit 0"} {
		writeSetupBin(t, dir, name, script)
	}
	return dir
}

func writeSetupBin(t *testing.T, dir, name, script string) {
	t.Helper()
	testutil.WriteScript(t, filepath.Join(dir, name), "#!/bin/sh\n"+script+"\n")
}

func TestPlatformSetup(t *testing.T) {
	for _, version := range []string{"v22.0.0", "v25.0.0", "v20.1.0", "unknown"} {
		t.Run(version, func(t *testing.T) {
			dir := setupBins(t, version)
			h := New(Deps{})
			status, err := h.CheckPlatformSetup(t.Context(), "codex")
			valid := version == "v22.0.0" || version == "v25.0.0"
			if err != nil || status.Ready || status.Installable != valid {
				t.Fatalf("status=%+v err=%v", status, err)
			}
			if status.Command != "pnpm add -g "+adapterPackage || len(status.Notes) == 0 {
				t.Fatalf("setup instructions missing: %+v", status)
			}
			writeSetupBin(t, dir, "codex-acp", "exit 0")
			status, err = h.CheckPlatformSetup(t.Context(), "codex")
			if err != nil || status.Ready != valid {
				t.Fatalf("status=%+v err=%v", status, err)
			}
			if err := os.Remove(filepath.Join(dir, "pnpm")); err != nil {
				t.Fatal(err)
			}
			status, _ = h.CheckPlatformSetup(t.Context(), "codex")
			if status.Ready != valid || status.Installable {
				t.Fatalf("pnpm should not be required for execution: %+v", status)
			}
		})
	}
}

func TestAntigravitySetupOnlyChecksExecutablePaths(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	marker := filepath.Join(dir, "launched")
	h := New(Deps{})
	check := func(wantReady bool) {
		t.Helper()
		setup, err := h.CheckPlatformSetup(t.Context(), "antigravity")
		if err != nil || setup.Ready != wantReady || setup.Installable || setup.Command != "" || len(setup.Checks) != 2 {
			t.Fatalf("setup=%+v err=%v", setup, err)
		}
	}
	check(false)
	writeSetupBin(t, dir, "agy", "echo launched > '"+marker+"'")
	check(false)
	writeSetupBin(t, dir, "tmux", "echo launched > '"+marker+"'")
	check(true)
	if _, err := h.InstallPlatformSetup(t.Context(), "antigravity"); err == nil {
		t.Fatal("offered to install agy")
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("dependency check executed a binary: %v", err)
	}
}

func TestGrokSetupRequiresTheCLIAndTmux(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	h := New(Deps{PlatformEnabled: func(id string) bool { return id == "grok" }})
	if setup, err := h.CheckPlatformSetup(t.Context(), "grok"); err != nil || setup.Ready || setup.Installable {
		t.Fatalf("setup=%+v err=%v", setup, err)
	}
	writeSetupBin(t, dir, "grok", "exit 1")
	if setup, err := h.CheckPlatformSetup(t.Context(), "grok"); err != nil || setup.Ready || len(setup.Checks) != 2 {
		t.Fatalf("setup without tmux=%+v err=%v", setup, err)
	}
	writeSetupBin(t, dir, "tmux", "exit 0")
	if setup, err := h.CheckPlatformSetup(t.Context(), "grok"); err != nil || !setup.Ready {
		t.Fatalf("setup=%+v err=%v", setup, err)
	}
	if _, err := h.InstallPlatformSetup(t.Context(), "grok"); err == nil {
		t.Fatal("offered to install grok")
	}
	found := false
	for _, check := range h.Doctor(t.Context()) {
		if check.ID == "grok" {
			found = !check.Required
		}
	}
	if !found {
		t.Fatal("Doctor omitted grok or made it block the dashboard")
	}
}

func TestJunieSetupRequiresTheCLIAndTmux(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	h := New(Deps{PlatformEnabled: func(id string) bool { return id == "junie" }})
	if setup, err := h.CheckPlatformSetup(t.Context(), "junie"); err != nil || setup.Ready || setup.Installable {
		t.Fatalf("setup=%+v err=%v", setup, err)
	}
	writeSetupBin(t, dir, "junie", "exit 1")
	if setup, err := h.CheckPlatformSetup(t.Context(), "junie"); err != nil || setup.Ready || len(setup.Checks) != 2 {
		t.Fatalf("setup without tmux=%+v err=%v", setup, err)
	}
	writeSetupBin(t, dir, "tmux", "exit 0")
	if setup, err := h.CheckPlatformSetup(t.Context(), "junie"); err != nil || !setup.Ready {
		t.Fatalf("setup=%+v err=%v", setup, err)
	}
	if _, err := h.InstallPlatformSetup(t.Context(), "junie"); err == nil {
		t.Fatal("offered to install junie")
	}
	found := false
	for _, check := range h.Doctor(t.Context()) {
		if check.ID == "junie" {
			found = !check.Required
		}
	}
	if !found {
		t.Fatal("Doctor omitted junie or made it block the dashboard")
	}
}

func TestKiroSetupRequiresTheCLIAndTmux(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	h := New(Deps{PlatformEnabled: func(id string) bool { return id == "kiro" }})
	if setup, err := h.CheckPlatformSetup(t.Context(), "kiro"); err != nil || setup.Ready || setup.Installable {
		t.Fatalf("setup=%+v err=%v", setup, err)
	}
	writeSetupBin(t, dir, "kiro-cli", "exit 1")
	if setup, err := h.CheckPlatformSetup(t.Context(), "kiro"); err != nil || setup.Ready || len(setup.Checks) != 2 {
		t.Fatalf("setup without tmux=%+v err=%v", setup, err)
	}
	writeSetupBin(t, dir, "tmux", "exit 0")
	if setup, err := h.CheckPlatformSetup(t.Context(), "kiro"); err != nil || !setup.Ready {
		t.Fatalf("setup=%+v err=%v", setup, err)
	}
	if _, err := h.InstallPlatformSetup(t.Context(), "kiro"); err == nil {
		t.Fatal("offered to install kiro")
	}
	found := false
	for _, check := range h.Doctor(t.Context()) {
		if check.ID == "kiro-cli" {
			found = !check.Required
		}
	}
	if !found {
		t.Fatal("Doctor omitted kiro or made it block the dashboard")
	}
}

func TestPlatformSetupInstall(t *testing.T) {
	dir := setupBins(t, "v22.0.0")
	args := filepath.Join(dir, "args")
	writeSetupBin(t, dir, "pnpm", "printf '%s\\n' \"$@\" > '"+args+"'\nprintf '#!/bin/sh\\nexit 0\\n' > '"+filepath.Join(dir, "codex-acp")+"'\n/bin/chmod +x '"+filepath.Join(dir, "codex-acp")+"'")
	h := New(Deps{})
	status, err := h.InstallPlatformSetup(t.Context(), "codex")
	if err != nil || !status.Ready {
		t.Fatalf("%+v %v", status, err)
	}
	got, err := os.ReadFile(args)
	if err != nil || string(got) != "add\n-g\n"+adapterPackage+"\n" {
		t.Fatalf("args=%s err=%v", got, err)
	}
	if _, err := h.InstallPlatformSetup(t.Context(), "codex"); err != nil {
		t.Fatal(err)
	}
}

func TestPlatformSetupInstallFailures(t *testing.T) {
	dir := setupBins(t, "v22.0.0")
	h := New(Deps{})
	if _, err := h.CheckPlatformSetup(t.Context(), "other"); err == nil {
		t.Fatal("accepted unknown platform")
	}
	if _, err := h.InstallPlatformSetup(t.Context(), "other"); err == nil {
		t.Fatal("installed unknown platform")
	}
	setupInstallMu.Lock()
	_, err := h.InstallPlatformSetup(t.Context(), "codex")
	setupInstallMu.Unlock()
	if err == nil {
		t.Fatal("accepted concurrent installation")
	}
	writeSetupBin(t, dir, "pnpm", "echo 'global bin missing' >&2\nexit 1")
	if _, err := h.InstallPlatformSetup(t.Context(), "codex"); err == nil || !strings.Contains(err.Error(), "global bin missing") {
		t.Fatalf("%v", err)
	}
	t.Setenv("CODEX_PATH", filepath.Join(dir, "missing"))
	if _, err := h.InstallPlatformSetup(t.Context(), "codex"); err == nil {
		t.Fatal("installed without prerequisites")
	}
	b := &setupOutput{}
	n, err := b.Write([]byte(strings.Repeat("x", 9000)))
	if err != nil || n != 9000 || len(b.text) != 8192 {
		t.Fatalf("n=%d len=%d err=%v", n, len(b.text), err)
	}
	_, _ = b.Write([]byte("ignored"))
	if len(b.text) != 8192 {
		t.Fatal("output exceeded limit")
	}
}

func TestPlatformSetupRequiresCodexForPinnedAdapter(t *testing.T) {
	for name, tc := range map[string]struct {
		codex, adapter     string // adapter "" is not installed
		ready, installable bool
	}{
		"old Codex, first install":        {codex: "0.165.9"},
		"minimum, first install":          {codex: "0.166.0", installable: true},
		"unreadable Codex, first install": {codex: "nightly"},
		"minimum prerelease, first":       {codex: "0.166.0-alpha.1"},
		"newer prerelease, first install": {codex: "0.181.0-alpha.1", installable: true},
		"old Codex, pinned adapter":       {codex: "0.164.0", adapter: adapterVersion},
		"minimum prerelease, pinned":      {codex: "0.166.0-alpha.1", adapter: adapterVersion},
		"old Codex, newer adapter":        {codex: "0.164.0", adapter: "3.0.0"},
		"old Codex, older adapter":        {codex: "0.164.0", adapter: "2.5.0", ready: true},
		"old Codex, unknown adapter":      {codex: "0.164.0", adapter: "custom", ready: true},
		"minimum, pinned adapter":         {codex: "0.166.0", adapter: adapterVersion, ready: true, installable: true},
		"unreadable Codex, pinned":        {codex: "nightly", adapter: adapterVersion, ready: true},
		"newer prerelease, pinned":        {codex: "0.181.0-alpha.1", adapter: adapterVersion, ready: true, installable: true},
	} {
		t.Run(name, func(t *testing.T) {
			dir := setupBins(t, "v22.0.0")
			marker := filepath.Join(dir, "installed")
			writeSetupBin(t, dir, "pnpm", "echo > '"+marker+"'")
			writeSetupBin(t, dir, "codex", "echo codex-cli "+tc.codex)
			if tc.adapter != "" {
				writeSetupBin(t, dir, "codex-acp", "echo adapter "+tc.adapter)
			}
			h := New(Deps{})
			status, err := h.CheckPlatformSetup(t.Context(), "codex")
			if err != nil || status.Ready != tc.ready || status.Installable != tc.installable {
				t.Fatalf("status = %+v, %v", status, err)
			}
			if tc.ready || tc.installable {
				return
			}
			if c := status.Checks[0]; c.OK || (tc.codex != "nightly" && !strings.Contains(c.Detail, tc.codex)) || !strings.Contains(c.Detail, adapterMinCodex) || c.Hint == "" {
				t.Fatalf("Codex check = %+v", c)
			}
			if _, err := h.InstallPlatformSetup(t.Context(), "codex"); err == nil {
				t.Fatal("installed an adapter this Codex cannot run")
			}
			if _, err := os.Stat(marker); !os.IsNotExist(err) {
				t.Fatalf("ran pnpm: %v", err)
			}
		})
	}
}

func TestPlatformSetupNeedsRunnableCodexToInstall(t *testing.T) {
	dir := setupBins(t, "v22.0.0")
	marker := filepath.Join(dir, "installed")
	writeSetupBin(t, dir, "pnpm", "echo > '"+marker+"'")
	writeSetupBin(t, dir, "codex", "echo codex-cli 0.180.0; exit 1")
	status, err := New(Deps{}).InstallPlatformSetup(t.Context(), "codex")
	if err == nil || status.Installable || status.Checks[0].OK {
		t.Fatalf("status = %+v, %v", status, err)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("ran pnpm: %v", err)
	}
}

func TestPlatformSetupSkipsAdapterProbeWithoutCodexVersion(t *testing.T) {
	dir := setupBins(t, "v22.0.0")
	marker := filepath.Join(dir, "probed")
	writeSetupBin(t, dir, "codex", "echo nightly")
	writeSetupBin(t, dir, "codex-acp", "echo > '"+marker+"'")
	status, err := New(Deps{}).CheckPlatformSetup(t.Context(), "codex")
	if err != nil || !status.Ready || status.Installable {
		t.Fatalf("status = %+v, %v", status, err)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("ran the adapter for a version that changes nothing: %v", err)
	}
}

func TestCopilotSetupRequiresTheCLIAndTmux(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	h := New(Deps{PlatformEnabled: func(id string) bool { return id == "copilot" }})
	if setup, err := h.CheckPlatformSetup(t.Context(), "copilot"); err != nil || setup.Ready || setup.Installable {
		t.Fatalf("setup=%+v err=%v", setup, err)
	}
	writeSetupBin(t, dir, "copilot", "exit 1")
	if setup, err := h.CheckPlatformSetup(t.Context(), "copilot"); err != nil || setup.Ready || len(setup.Checks) != 2 {
		t.Fatalf("setup without tmux=%+v err=%v", setup, err)
	}
	writeSetupBin(t, dir, "tmux", "exit 0")
	if setup, err := h.CheckPlatformSetup(t.Context(), "copilot"); err != nil || !setup.Ready {
		t.Fatalf("setup=%+v err=%v", setup, err)
	}
	if _, err := h.InstallPlatformSetup(t.Context(), "copilot"); err == nil {
		t.Fatal("offered to install copilot")
	}
	found := false
	for _, check := range h.Doctor(t.Context()) {
		if check.ID == "copilot" {
			found = !check.Required
		}
	}
	if !found {
		t.Fatal("Doctor omitted copilot or made it block the dashboard")
	}
}
