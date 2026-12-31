package local

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	log "github.com/sirupsen/logrus"

	"github.com/ocman/ocman/internal/hostsvc"
)

// adapterIssue is why the last automatic upgrade left an old adapter in place.
type adapterIssue struct{ detail, hint string }

// The adapter is installed once per user, so its state is shared by all hosts.
var (
	adapterIssueMu sync.Mutex
	adapterProblem *adapterIssue
	// adapterUpgrading is set while the outcome is still open. The holder of
	// setupInstallMu owns it.
	adapterUpgrading atomic.Bool
)

func setAdapterProblem(p *adapterIssue) {
	adapterIssueMu.Lock()
	defer adapterIssueMu.Unlock()
	adapterProblem = p
}

// UpgradeCodexAdapter brings an outdated Codex adapter to the pinned version
// when this machine has an enabled Codex connection. It never does a first
// install. The upgrade runs in the background, and Doctor reports it as pending
// from the moment this returns. It is detached from ctx: killing pnpm halfway
// could leave no adapter at all.
func (h *Host) UpgradeCodexAdapter(ctx context.Context) {
	if h.enabledConnectionKinds(ctx)["codex"] && ctx.Err() == nil && beginAdapterUpgrade() {
		go runAdapterUpgrade()
	}
}

// beginAdapterUpgrade reports false when an installation is already running.
// Otherwise runAdapterUpgrade must follow.
func beginAdapterUpgrade() bool {
	if !setupInstallMu.TryLock() {
		return false
	}
	adapterUpgrading.Store(true)
	return true
}

func runAdapterUpgrade() {
	defer setupInstallMu.Unlock()
	defer adapterUpgrading.Store(false)
	path, installed, outdated := installedAdapter(context.Background())
	if !outdated {
		setAdapterProblem(nil)
		return
	}
	fields := log.Fields{"from": installed, "to": adapterVersion}
	problem := replaceAdapter(path, installed)
	setAdapterProblem(problem)
	if problem != nil {
		log.WithFields(fields).Warn("Codex adapter not upgraded: " + problem.detail)
		return
	}
	log.WithFields(fields).Info("upgraded the Codex adapter")
}

// installedAdapter reports the adapter on PATH and whether it is older than
// the pinned version. A version it cannot read counts as current.
func installedAdapter(ctx context.Context) (path, version string, outdated bool) {
	path, err := lookPath("codex-acp")
	if err != nil {
		return "", "", false
	}
	version = commandVersion(ctx, path)
	return path, version, olderVersion(version, adapterVersion)
}

func replaceAdapter(path, installed string) *adapterIssue {
	stale := fmt.Sprintf("Version %s is installed; Ocman expects %s. ", installed, adapterVersion)
	byHand := "Ocman keeps using the installed adapter. To upgrade it yourself, run pnpm add -g " + adapterPackage + ", then re-check."

	codex := codexExecutable()
	version, supported := codexVersion(context.Background(), codex)
	if version == "" {
		return &adapterIssue{stale + "It needs Codex CLI " + adapterMinCodex + " or newer, but the version of the Codex CLI could not be read.",
			"Ocman keeps using the installed adapter. Check that " + codex + " --version works on Ocman's PATH, then restart Ocman."}
	}
	if !supported {
		return &adapterIssue{stale + "It needs Codex CLI " + adapterMinCodex + " or newer, but " + version + " is installed.",
			"Ocman keeps using the installed adapter. Update the Codex CLI, then restart Ocman."}
	}
	pnpm, err := lookPath("pnpm")
	if err != nil {
		return &adapterIssue{stale + "pnpm is not on Ocman's PATH, so Ocman cannot upgrade it.", byHand}
	}
	env := pnpmEnv(path)
	owned, err := pnpmInstalled(pnpm, env, path, installed)
	if err != nil {
		return &adapterIssue{stale + "Asking pnpm about it failed: " + err.Error(), byHand}
	}
	if !owned {
		return &adapterIssue{stale + "It was not installed with pnpm, so Ocman does not upgrade it.",
			"Ocman keeps using the installed adapter. Upgrade " + path + " the way you installed it, then re-check."}
	}
	if err := installAdapter(pnpm, env); err != nil {
		return &adapterIssue{stale + "The automatic upgrade failed: " + err.Error(), byHand}
	}
	if _, version, _ := installedAdapter(context.Background()); version != adapterVersion {
		return &adapterIssue{stale + "pnpm finished, but the adapter did not change.", byHand}
	}
	return nil
}

// installAdapter runs the pinned install in its own process group and writes
// its output to an unlinked file, so that it can finish when Ocman stops.
func installAdapter(pnpm string, env []string) error {
	output, err := os.CreateTemp("", "ocman-adapter-*")
	if err != nil {
		return err
	}
	defer func() { _ = output.Close() }()
	_ = os.Remove(output.Name())
	ctx, cancel := context.WithTimeout(context.Background(), adapterInstallTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, pnpm, "add", "-g", adapterPackage)
	cmd.Env = env
	cmd.Stdout, cmd.Stderr = output, output
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	if err := cmd.Run(); err != nil {
		text, _ := io.ReadAll(io.NewSectionReader(output, 0, 8192))
		return fmt.Errorf("%w: %s", err, strings.TrimSpace(string(text)))
	}
	return nil
}

// pnpmEnv names pnpm's global directory when the environment does not, as for
// a service or an app started from Finder. pnpm puts executables directly in it.
func pnpmEnv(adapter string) []string {
	env := os.Environ()
	if os.Getenv("PNPM_HOME") == "" {
		env = append(env, "PNPM_HOME="+filepath.Dir(adapter))
	}
	return env
}

// pnpmInstalled reports whether the adapter on PATH is pnpm's own global
// install of this version, rather than npm's, a linked checkout or a wrapper.
func pnpmInstalled(pnpm string, env []string, adapter, version string) (bool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	run := func(args ...string) ([]byte, error) {
		cmd := exec.CommandContext(ctx, pnpm, args...)
		cmd.Env, cmd.WaitDelay = env, time.Second
		out, err := cmd.Output()
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return nil, fmt.Errorf("%w: %s", err, strings.TrimSpace(string(append(out, exit.Stderr...))))
		}
		return out, err
	}
	out, err := run("ls", "-g", "--json", "--depth", "0")
	if err != nil {
		return false, err
	}
	var projects []struct {
		Dependencies map[string]struct {
			Version string `json:"version"`
		} `json:"dependencies"`
	}
	if err := json.Unmarshal(out, &projects); err != nil {
		return false, fmt.Errorf("reading pnpm's package list: %w", err)
	}
	listed := false
	for _, p := range projects {
		listed = listed || p.Dependencies[adapterName].Version == version
	}
	if !listed {
		return false, nil
	}
	bin, err := run("bin", "-g")
	if err != nil {
		return false, err
	}
	return sameDir(strings.TrimSpace(string(bin)), filepath.Dir(adapter)), nil
}

func sameDir(a, b string) bool {
	x, errX := os.Stat(a)
	y, errY := os.Stat(b)
	return errX == nil && errY == nil && os.SameFile(x, y)
}

// adapterVersionChecks reports a failed automatic upgrade until the adapter
// is current, so that a manual upgrade clears it on the next check.
func adapterVersionChecks(ctx context.Context) []hostsvc.DoctorCheck {
	const id, label = "codex-acp-version", "Codex ACP adapter version"
	if adapterUpgrading.Load() {
		return []hostsvc.DoctorCheck{{ID: id, Label: label, OK: true, Pending: true, Detail: "Checking for an upgrade to " + adapterVersion}}
	}
	adapterIssueMu.Lock()
	problem := adapterProblem
	adapterIssueMu.Unlock()
	if problem == nil {
		return nil
	}
	if _, version, outdated := installedAdapter(ctx); version != "" && !outdated {
		setAdapterProblem(nil)
		return nil
	}
	return []hostsvc.DoctorCheck{{ID: id, Label: label, Detail: problem.detail, Hint: problem.hint}}
}
