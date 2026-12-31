package junie

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/ocman/ocman/internal/platforms"
)

const connectionMessage = "Uses the Junie configuration and sign-in of the machine running Ocman. Run junie there and sign in before starting a session. Ocman trusts every project you open with Junie, so a project's own hooks and MCP servers can run. You can continue sessions from the Junie CLI here once no other Junie has them open."

// runVersion is a seam so tests never launch a real junie. Junie writes a log to
// its home even for this, so env names the home.
var runVersion = func(ctx context.Context, cli string, env []string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, cli, "--version")
	cmd.Env, cmd.WaitDelay = env, time.Second
	return cmd.Output()
}

// InspectConfiguration checks the CLI before a connection is composed. It
// never starts an ACP session or a model request, and does not check the login.
func InspectConfiguration(ctx context.Context) (platforms.ConnectionInspection, error) {
	return inspect(ctx, "junie", os.Environ())
}

func (p *Platform) InspectConnection(ctx context.Context) (platforms.ConnectionInspection, error) {
	return inspect(ctx, p.CLI, childEnv(p.Root))
}

func inspect(ctx context.Context, cli string, env []string) (platforms.ConnectionInspection, error) {
	check := platforms.ConnectionPrerequisite{Label: "Junie CLI", Detail: "junie not found on PATH. Install it from https://junie.jetbrains.com/docs/junie-cli.html."}
	out := platforms.ConnectionInspection{Message: connectionMessage}
	if path, err := exec.LookPath(cli); err == nil {
		probe, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		data, err := runVersion(probe, path, env)
		if ctx.Err() != nil {
			return platforms.ConnectionInspection{}, ctx.Err()
		}
		// "Junie version: 26.12.2 (4327.12)"
		rest, named := strings.CutPrefix(strings.TrimSpace(string(data)), "Junie version: ")
		fields := strings.Fields(rest)
		if err != nil || !named || len(fields) == 0 || len(fields[0]) > 64 {
			check.Detail = "junie --version failed. Check the installed CLI."
		} else {
			check.OK, out.NativeVersion, check.Detail = true, fields[0], "junie "+fields[0]
		}
	}
	tmux := platforms.ConnectionPrerequisite{Label: "tmux", Detail: "tmux not found on PATH. Install tmux on the machine running Ocman."}
	if path, err := exec.LookPath("tmux"); err == nil {
		tmux.OK, tmux.Detail = true, path
	}
	out.Ready, out.Prerequisites = check.OK && tmux.OK, []platforms.ConnectionPrerequisite{check, tmux}
	return out, nil
}
