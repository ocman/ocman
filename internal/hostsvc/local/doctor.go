package local

import (
	"context"
	"os"
	"os/exec"

	"github.com/ocman/ocman/internal/hostsvc"
	"github.com/ocman/ocman/internal/platforms"
	log "github.com/sirupsen/logrus"
)

var lookPath = exec.LookPath

// Doctor reports this machine's prerequisite checks, in display order.
func (h *Host) Doctor(ctx context.Context) []hostsvc.DoctorCheck {
	kinds := h.enabledConnectionKinds(ctx)
	antigravity := kinds["antigravity"] || (h.deps.PlatformEnabled != nil && h.deps.PlatformEnabled("antigravity"))
	checks := []hostsvc.DoctorCheck{
		binCheck("tmux", "tmux", true, "Install tmux with your package manager (macOS: brew install tmux), then re-check."),
		binCheck("node", "Node.js", true, "Install Node.js from https://nodejs.org, then re-check."),
		binCheck("git", "git", true, "brew install git"),
	}
	if h.deps.PlatformEnabled == nil || h.deps.PlatformEnabled(string(platforms.OpenCodeID)) {
		checks = append([]hostsvc.DoctorCheck{binCheck(string(platforms.OpenCodeID), "OpenCode", true, "Install OpenCode: https://opencode.ai")}, checks...)
	}
	if kinds["codex"] || (h.deps.PlatformEnabled != nil && h.deps.PlatformEnabled("codex")) {
		checks = append(checks,
			binCheck("codex", "Codex CLI", true, "Install Codex CLI, then run codex login: https://developers.openai.com/codex/cli"),
			binCheck("codex-acp", "Codex ACP adapter", true, "With Node.js 22+ installed, run pnpm add -g "+adapterPackage+". If pnpm has no global bin directory, run pnpm setup and reopen your terminal. Ensure PNPM_HOME is on Ocman's PATH, then re-check."))
		checks = append(checks, adapterVersionChecks(ctx)...)
	}
	if antigravity {
		// agy gates Antigravity execution, and the connection check reports readiness.
		agy := antigravityCLICheck()
		agy.Required = false
		checks = append(checks, agy)
	}
	if kinds["grok"] || (h.deps.PlatformEnabled != nil && h.deps.PlatformEnabled("grok")) {
		grok := grokCLICheck()
		grok.Required = false
		checks = append(checks, grok)
	}
	if kinds["junie"] || (h.deps.PlatformEnabled != nil && h.deps.PlatformEnabled("junie")) {
		junie := junieCLICheck()
		junie.Required = false
		checks = append(checks, junie)
	}
	if kinds["kiro"] || (h.deps.PlatformEnabled != nil && h.deps.PlatformEnabled("kiro")) {
		kiro := kiroCLICheck()
		kiro.Required = false
		checks = append(checks, kiro)
	}
	if kinds["copilot"] || (h.deps.PlatformEnabled != nil && h.deps.PlatformEnabled("copilot")) {
		copilot := copilotCLICheck()
		copilot.Required = false
		checks = append(checks, copilot)
	}
	if h.deps.StateDir != "" {
		checks = append(checks, stateDirCheck(h.deps.StateDir))
	}
	return checks
}

// enabledConnectionKinds lets named connections, registered under their
// connection IDs, still show their native kind's prerequisites.
func (h *Host) enabledConnectionKinds(ctx context.Context) map[string]bool {
	kinds := map[string]bool{}
	if h.deps.ConnectionStore == nil {
		return kinds
	}
	collection, err := h.deps.ConnectionStore.Read(ctx)
	if err != nil {
		log.WithError(err).Warn("doctor: reading platform connections")
		return kinds
	}
	for _, c := range collection.Connections {
		kinds[c.Kind] = kinds[c.Kind] || c.Enabled
	}
	return kinds
}

func binCheck(bin, label string, required bool, hint string) hostsvc.DoctorCheck {
	c := hostsvc.DoctorCheck{ID: bin, Label: label, Required: required}
	if path, err := lookPath(bin); err == nil {
		c.OK, c.Detail = true, path
	} else {
		c.Detail, c.Hint = bin+" not found on PATH", hint
	}
	return c
}

func stateDirCheck(dir string) hostsvc.DoctorCheck {
	c := hostsvc.DoctorCheck{ID: "state-dir", Label: "State directory", Required: true, Detail: dir}
	f, err := os.CreateTemp(dir, ".doctor-*")
	if err != nil {
		c.Detail, c.Hint = err.Error(), "Make "+dir+" writable by your user"
		return c
	}
	_ = f.Close()
	_ = os.Remove(f.Name())
	c.OK = true
	return c
}
