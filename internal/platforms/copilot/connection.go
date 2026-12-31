package copilot

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/ocman/ocman/internal/platforms"
)

const connectionMessage = "Uses the GitHub Copilot configuration and sign-in of the machine running Ocman. Run copilot login there before starting a session. You can continue sessions from the Copilot CLI here once no other Copilot has them open."

// minVersion is the first Copilot CLI whose ACP server marks a subagent's
// updates. It could close a session since 1.0.78. Ocman needs both.
var minVersion = [3]int{1, 0, 81}

var versionPattern = regexp.MustCompile(`\b(\d{1,6})\.(\d{1,6})\.(\d{1,6})\b`)

// runVersion is a seam so tests never launch a real copilot.
var runVersion = func(ctx context.Context, cli string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, cli, "--version")
	cmd.WaitDelay = time.Second
	return cmd.Output()
}

// InspectConfiguration checks the CLI before a connection is composed. It
// never starts an ACP session or a model request, and does not check the login.
func InspectConfiguration(ctx context.Context) (platforms.ConnectionInspection, error) {
	return inspect(ctx, "copilot")
}

func (p *Platform) InspectConnection(ctx context.Context) (platforms.ConnectionInspection, error) {
	return inspect(ctx, p.CLI)
}

func inspect(ctx context.Context, cli string) (platforms.ConnectionInspection, error) {
	check := platforms.ConnectionPrerequisite{Label: "GitHub Copilot CLI", Detail: "copilot not found on PATH. Install it from https://docs.github.com/copilot/how-tos/copilot-cli."}
	out := platforms.ConnectionInspection{Message: connectionMessage}
	if path, err := exec.LookPath(cli); err == nil {
		probe, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		version, err := nativeVersion(probe, path)
		if ctx.Err() != nil {
			return platforms.ConnectionInspection{}, ctx.Err()
		}
		name := strings.Join(version, ".")
		switch {
		case err != nil:
			check.Detail = "copilot --version failed. Check the installed CLI."
		case !atLeast(version, minVersion):
			out.NativeVersion = name
			check.Detail = "copilot " + name + " is too old. Ocman needs 1.0.81 or newer. Run copilot update."
		default:
			check.OK, out.NativeVersion, check.Detail = true, name, "copilot "+name
		}
	}
	tmux := platforms.ConnectionPrerequisite{Label: "tmux", Detail: "tmux not found on PATH. Install tmux on the machine running Ocman."}
	if path, err := exec.LookPath("tmux"); err == nil {
		tmux.OK, tmux.Detail = true, path
	}
	out.Ready, out.Prerequisites = check.OK && tmux.OK, []platforms.ConnectionPrerequisite{check, tmux}
	return out, nil
}

// nativeVersion returns the three numbers of the CLI's version.
func nativeVersion(ctx context.Context, cli string) ([]string, error) {
	data, err := runVersion(ctx, cli)
	if err != nil {
		return nil, fmt.Errorf("copilot --version: %w", err)
	}
	first, _, _ := strings.Cut(string(data), "\n")
	version := versionPattern.FindStringSubmatch(first)
	if version == nil {
		return nil, errors.New("copilot --version names no version")
	}
	return version[1:], nil
}

func atLeast(version []string, minimum [3]int) bool {
	for i, least := range minimum {
		if n, _ := strconv.Atoi(version[i]); n != least {
			return n > least
		}
	}
	return true
}
