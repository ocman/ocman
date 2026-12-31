package local

import (
	"context"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ocman/ocman/internal/hostsvc"
)

const adapterInstallTimeout = 2 * time.Minute

const antigravityInstallHint = "Install the Antigravity CLI from https://antigravity.google/cli and ensure agy is on Ocman's PATH. On the owning machine, run agy and sign in before starting a session."

func antigravityCLICheck() hostsvc.DoctorCheck {
	return binCheck("agy", "Antigravity CLI", true, antigravityInstallHint)
}

const grokInstallHint = "Install the Grok CLI from https://docs.grok.com/build/overview and ensure grok is on Ocman's PATH. On the owning machine, run grok login."

func grokCLICheck() hostsvc.DoctorCheck {
	return binCheck("grok", "Grok CLI", true, grokInstallHint)
}

const junieInstallHint = "Install the Junie CLI from https://junie.jetbrains.com/docs/junie-cli.html and ensure junie is on Ocman's PATH. On the owning machine, run junie and sign in."

func junieCLICheck() hostsvc.DoctorCheck {
	return binCheck("junie", "Junie CLI", true, junieInstallHint)
}

const kiroInstallHint = "Install the Kiro CLI from https://kiro.dev/docs/cli/ and ensure kiro-cli is on Ocman's PATH. On the owning machine, run kiro-cli login."

func kiroCLICheck() hostsvc.DoctorCheck {
	return binCheck("kiro-cli", "Kiro CLI", true, kiroInstallHint)
}

const copilotInstallHint = "Install GitHub Copilot CLI from https://docs.github.com/copilot/how-tos/copilot-cli and ensure copilot is on Ocman's PATH. On the owning machine, run copilot login."

func copilotCLICheck() hostsvc.DoctorCheck {
	return binCheck("copilot", "GitHub Copilot CLI", true, copilotInstallHint)
}

var setupInstallMu sync.Mutex

func (h *Host) CheckPlatformSetup(ctx context.Context, id string) (hostsvc.PlatformSetup, error) {
	if id == "antigravity" {
		agy := antigravityCLICheck()
		tmux := binCheck("tmux", "tmux", true, "Install tmux on the machine running Ocman.")
		return hostsvc.PlatformSetup{Ready: agy.OK && tmux.OK, Checks: []hostsvc.DoctorCheck{agy, tmux}, Notes: []string{
			"Antigravity uses the existing sign-in on the machine running Ocman. Run agy and sign in first. This check only verifies that agy and tmux are on PATH.",
		}}, nil
	}
	if id == "grok" {
		grok := grokCLICheck()
		tmux := binCheck("tmux", "tmux", true, "Install tmux on the machine running Ocman.")
		return hostsvc.PlatformSetup{Ready: grok.OK && tmux.OK, Checks: []hostsvc.DoctorCheck{grok, tmux}, Notes: []string{
			"Grok uses the existing configuration and sign-in on the machine running Ocman. Run grok login first. This check only verifies that grok and tmux are on PATH.",
			"Sessions started in the Grok CLI are imported. Your first message continues one in Ocman, unless another Grok has it open.",
		}}, nil
	}
	if id == "junie" {
		junie := junieCLICheck()
		tmux := binCheck("tmux", "tmux", true, "Install tmux on the machine running Ocman.")
		return hostsvc.PlatformSetup{Ready: junie.OK && tmux.OK, Checks: []hostsvc.DoctorCheck{junie, tmux}, Notes: []string{
			"Junie uses the existing configuration and sign-in on the machine running Ocman. Run junie and sign in first. This check only verifies that junie and tmux are on PATH.",
			"Ocman trusts every project you open with Junie, so a project's own hooks and MCP servers can run.",
			"Sessions started in the Junie CLI are imported. Your first message continues one in Ocman, unless another Junie has it open.",
		}}, nil
	}
	if id == "kiro" {
		kiro := kiroCLICheck()
		tmux := binCheck("tmux", "tmux", true, "Install tmux on the machine running Ocman.")
		return hostsvc.PlatformSetup{Ready: kiro.OK && tmux.OK, Checks: []hostsvc.DoctorCheck{kiro, tmux}, Notes: []string{
			"Kiro uses the existing configuration and sign-in on the machine running Ocman. Run kiro-cli login first. This check only verifies that kiro-cli and tmux are on PATH.",
			"Sessions started in the Kiro CLI are imported. Your first message continues one in Ocman, unless another Kiro program has it open.",
		}}, nil
	}
	if id == "copilot" {
		copilot := copilotCLICheck()
		tmux := binCheck("tmux", "tmux", true, "Install tmux on the machine running Ocman.")
		return hostsvc.PlatformSetup{Ready: copilot.OK && tmux.OK, Checks: []hostsvc.DoctorCheck{copilot, tmux}, Notes: []string{
			"GitHub Copilot uses the existing configuration and sign-in on the machine running Ocman. Run copilot login first. This check only verifies that copilot and tmux are on PATH.",
			"Ocman needs Copilot CLI 1.0.81 or newer. Run copilot update to get the latest version.",
			"Sessions started in the Copilot CLI are imported. Your first message continues one in Ocman, unless another Copilot has it open.",
		}}, nil
	}
	if id != "codex" {
		return hostsvc.PlatformSetup{}, fmt.Errorf("unsupported platform setup %q", id)
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	checks := []hostsvc.DoctorCheck{
		binCheck(codexExecutable(), "Codex CLI", true, "Install the Codex CLI and sign in with codex login."),
		binCheck("node", "Node.js 22+", true, "Install Node.js 22 or newer."),
		binCheck("codex-acp", "Codex ACP adapter", true, "Install the adapter on this machine and ensure PNPM_HOME is on Ocman's PATH."),
		binCheck("pnpm", "pnpm installer", false, "Install pnpm to use the Install button, or install the adapter manually."),
	}
	if checks[1].OK {
		out, err := exec.CommandContext(ctx, checks[1].Detail, "--version").Output()
		major, parseErr := strconv.Atoi(strings.Split(strings.TrimPrefix(strings.TrimSpace(string(out)), "v"), ".")[0])
		checks[1].OK = err == nil && parseErr == nil && major >= 22
		if !checks[1].OK {
			checks[1].Detail = "Node.js 22 or newer is required"
			checks[1].Hint = "Upgrade Node.js on the machine running Ocman."
		}
	}
	supported := requireAdapterCodex(ctx, &checks[0], checks[2])
	return hostsvc.PlatformSetup{Ready: checks[0].OK && checks[1].OK && checks[2].OK,
		Installable: supported && checks[1].OK && checks[3].OK,
		Command:     "pnpm add -g " + adapterPackage, Notes: codexSetupNotes, Checks: checks}, nil
}

// requireAdapterCodex reports whether the CLI is verified to support the pinned
// adapter, which installing it requires. An adapter that is already installed
// needs less: its Codex check fails only when the two are known not to match.
func requireAdapterCodex(ctx context.Context, codex *hostsvc.DoctorCheck, adapter hostsvc.DoctorCheck) (supported bool) {
	if !codex.OK {
		return false
	}
	version, supported := codexVersion(ctx, codex.Detail)
	if supported {
		return true
	}
	if adapter.OK {
		if version == "" {
			return false
		}
		if installed := commandVersion(ctx, adapter.Detail); installed == "" || olderVersion(installed, adapterVersion) {
			return false
		}
	}
	codex.OK = false
	if version == "" {
		codex.Detail = "The version could not be read; the adapter needs " + adapterMinCodex + " or newer"
		codex.Hint = "Check that codex --version works on the machine running Ocman, then check again."
		return false
	}
	codex.Detail = "Version " + version + " is installed; the adapter needs " + adapterMinCodex + " or newer"
	codex.Hint = "Update the Codex CLI on the machine running Ocman, then check again."
	return false
}

var codexSetupNotes = []string{
	"Codex requires the Codex CLI " + adapterMinCodex + " or newer, Node.js 22 or newer and the Codex ACP adapter on the machine running Ocman.",
	"Install runs the command below as Ocman's user on that machine. It does not install Node.js, pnpm or the Codex CLI.",
	"After that, Ocman upgrades an adapter installed with pnpm by itself when it starts.",
	"If pnpm has no global bin directory, run pnpm setup and reopen your terminal. Ensure PNPM_HOME is on Ocman's PATH. Restart Ocman if its PATH changed.",
	"Sign in separately with codex login. This check verifies dependencies, not your login.",
}

func (h *Host) InstallPlatformSetup(ctx context.Context, id string) (hostsvc.PlatformSetup, error) {
	if id == "antigravity" {
		return hostsvc.PlatformSetup{}, fmt.Errorf("%s", antigravityInstallHint)
	}
	if id == "grok" {
		return hostsvc.PlatformSetup{}, fmt.Errorf("%s", grokInstallHint)
	}
	if id == "junie" {
		return hostsvc.PlatformSetup{}, fmt.Errorf("%s", junieInstallHint)
	}
	if id == "kiro" {
		return hostsvc.PlatformSetup{}, fmt.Errorf("%s", kiroInstallHint)
	}
	if id == "copilot" {
		return hostsvc.PlatformSetup{}, fmt.Errorf("%s", copilotInstallHint)
	}
	if !setupInstallMu.TryLock() {
		return hostsvc.PlatformSetup{}, fmt.Errorf("an adapter installation is already running")
	}
	defer setupInstallMu.Unlock()
	status, err := h.CheckPlatformSetup(ctx, id)
	if err != nil || status.Ready {
		return status, err
	}
	if !status.Installable {
		return status, fmt.Errorf("install Codex CLI %s+, Node.js 22+ and pnpm before installing the adapter", adapterMinCodex)
	}
	ctx, cancel := context.WithTimeout(ctx, adapterInstallTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, status.Checks[3].Detail, "add", "-g", adapterPackage)
	cmd.WaitDelay = time.Second
	output := &setupOutput{}
	cmd.Stdout, cmd.Stderr = output, output
	if err := cmd.Run(); err != nil {
		return status, fmt.Errorf("adapter installation failed: %w: %s", err, output.text)
	}
	return h.CheckPlatformSetup(ctx, id)
}

// Keep package-manager errors useful without retaining unbounded output.
type setupOutput struct{ text string }

func (b *setupOutput) Write(p []byte) (int, error) {
	n := len(p)
	if remaining := 8192 - len(b.text); remaining > 0 {
		b.text += string(p[:min(remaining, n)])
	}
	return n, nil
}
