package copilot

import (
	"context"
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
		data, err := runVersion(probe, path)
		if ctx.Err() != nil {
			return platforms.ConnectionInspection{}, ctx.Err()
		}
		first, _, _ := strings.Cut(string(data), "\n")
		version := versionPattern.FindStringSubmatch(first)
		switch {
		case err != nil || version == nil:
			check.Detail = "copilot --version failed. Check the installed CLI."
		case !supported(version[1:]):
			out.NativeVersion = version[0]
			check.Detail = "copilot " + version[0] + " is too old. Ocman needs 1.0.81 or newer. Run copilot update."
		default:
			check.OK, out.NativeVersion, check.Detail = true, version[0], "copilot "+version[0]
		}
	}
	tmux := platforms.ConnectionPrerequisite{Label: "tmux", Detail: "tmux not found on PATH. Install tmux on the machine running Ocman."}
	if path, err := exec.LookPath("tmux"); err == nil {
		tmux.OK, tmux.Detail = true, path
	}
	out.Ready, out.Prerequisites = check.OK && tmux.OK, []platforms.ConnectionPrerequisite{check, tmux}
	return out, nil
}

func supported(version []string) bool {
	for i, least := range minVersion {
		if n, _ := strconv.Atoi(version[i]); n != least {
			return n > least
		}
	}
	return true
}
