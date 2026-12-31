package kiro

import (
	"context"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/ocman/ocman/internal/platforms"
)

const cliName = "kiro-cli"

// minMajor is the first Kiro CLI whose main engine is V3.
const minMajor = 3

const connectionMessage = "Uses the Kiro configuration and sign-in of the machine running Ocman. Run kiro-cli login there before starting a session. You can continue sessions from the Kiro CLI here once no other Kiro has them open."

// runVersion is a seam so tests never launch a real kiro-cli.
var runVersion = func(ctx context.Context, cli string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, cli, "--version")
	cmd.WaitDelay = time.Second
	return cmd.Output()
}

// InspectConfiguration checks the CLI before a connection is composed. It
// never starts an ACP session or a model request, and does not check the login.
func InspectConfiguration(ctx context.Context) (platforms.ConnectionInspection, error) {
	return inspect(ctx, cliName)
}

func (p *Platform) InspectConnection(ctx context.Context) (platforms.ConnectionInspection, error) {
	return inspect(ctx, p.CLI)
}

func inspect(ctx context.Context, cli string) (platforms.ConnectionInspection, error) {
	check := platforms.ConnectionPrerequisite{Label: "Kiro CLI", Detail: "kiro-cli not found on PATH. Install it from https://kiro.dev/docs/cli/."}
	out := platforms.ConnectionInspection{Message: connectionMessage}
	if path, err := exec.LookPath(cli); err == nil {
		probe, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		data, err := runVersion(probe, path)
		if ctx.Err() != nil {
			return platforms.ConnectionInspection{}, ctx.Err()
		}
		version, major := parseVersion(data)
		switch {
		case err != nil || version == "":
			check.Detail = "kiro-cli --version failed. Check the installed CLI."
		case major < minMajor:
			check.Detail = fmt.Sprintf("kiro-cli %s is too old. Update it to version %d or later.", version, minMajor)
		default:
			check.OK, out.NativeVersion, check.Detail = true, version, "kiro-cli "+version
		}
	}
	tmux := platforms.ConnectionPrerequisite{Label: "tmux", Detail: "tmux not found on PATH. Install tmux on the machine running Ocman."}
	if path, err := exec.LookPath("tmux"); err == nil {
		tmux.OK, tmux.Detail = true, path
	}
	out.Ready, out.Prerequisites = check.OK && tmux.OK, []platforms.ConnectionPrerequisite{check, tmux}
	return out, nil
}

// parseVersion reads "kiro-cli 3.14.0". The version is empty if data is
// anything else.
func parseVersion(data []byte) (version string, major int) {
	fields := strings.Fields(string(data))
	if len(fields) < 2 || fields[0] != cliName || len(fields[1]) > 64 {
		return "", 0
	}
	first, _, _ := strings.Cut(fields[1], ".")
	major, err := strconv.Atoi(first)
	if err != nil {
		return "", 0
	}
	return fields[1], major
}
