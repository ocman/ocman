package local

import (
	"context"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

const (
	adapterName    = "@agentclientprotocol/codex-acp"
	adapterVersion = "2.18.0"
	adapterPackage = adapterName + "@" + adapterVersion
	// adapterMinCodex is the oldest Codex CLI the pinned adapter supports.
	adapterMinCodex = "0.166.0"
)

func codexExecutable() string {
	if codex := os.Getenv("CODEX_PATH"); codex != "" {
		return codex
	}
	return "codex"
}

// commandVersion returns the x.y.z version `bin --version` ends with, or "".
func commandVersion(ctx context.Context, bin string) string {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "--version")
	cmd.WaitDelay = time.Second
	out, err := cmd.Output()
	fields := strings.Fields(string(out))
	if err != nil || len(fields) == 0 {
		return ""
	}
	version := fields[len(fields)-1]
	if _, ok := parseVersion(version); !ok {
		return ""
	}
	return version
}

// olderVersion compares x.y.z versions. Anything else, such as a
// prerelease, is never older.
func olderVersion(version, than string) bool {
	a, okA := parseVersion(version)
	b, okB := parseVersion(than)
	if !okA || !okB {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return a[i] < b[i]
		}
	}
	return false
}

func parseVersion(s string) (v [3]int, ok bool) {
	parts := strings.Split(s, ".")
	if len(parts) != len(v) {
		return v, false
	}
	for i, part := range parts {
		n, err := strconv.Atoi(part)
		if err != nil || n < 0 {
			return v, false
		}
		v[i] = n
	}
	return v, true
}
