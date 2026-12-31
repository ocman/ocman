package grok

import (
	"context"
	"os/exec"
	"strings"
	"time"

	"github.com/ocman/ocman/internal/platforms"
)

const connectionMessage = "Uses the Grok configuration and sign-in of the machine running Ocman. Run grok login there before starting a session. You can continue sessions from the Grok CLI here once no other Grok has them open."

// runVersion is a seam so tests never launch a real grok.
var runVersion = func(ctx context.Context, cli string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, cli, "--version")
	cmd.WaitDelay = time.Second
	return cmd.Output()
}

// InspectConfiguration checks the CLI before a connection is composed. It
// never starts an ACP session or a model request, and does not check the login.
func InspectConfiguration(ctx context.Context) (platforms.ConnectionInspection, error) {
	return inspect(ctx, "grok")
}

func (p *Platform) InspectConnection(ctx context.Context) (platforms.ConnectionInspection, error) {
	return inspect(ctx, p.CLI)
}

func inspect(ctx context.Context, cli string) (platforms.ConnectionInspection, error) {
	check := platforms.ConnectionPrerequisite{Label: "Grok CLI", Detail: "grok not found on PATH. Install it from https://docs.grok.com/build/overview."}
	out := platforms.ConnectionInspection{Message: connectionMessage}
	if path, err := exec.LookPath(cli); err == nil {
		probe, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		data, err := runVersion(probe, path)
		if ctx.Err() != nil {
			return platforms.ConnectionInspection{}, ctx.Err()
		}
		// "grok 2.0.31 (commit) [channel]"
		fields := strings.Fields(string(data))
		if err != nil || len(fields) < 2 || fields[0] != "grok" || len(fields[1]) > 64 {
			check.Detail = "grok --version failed. Check the installed CLI."
		} else {
			check.OK, out.NativeVersion, check.Detail = true, fields[1], "grok "+fields[1]
		}
	}
	tmux := platforms.ConnectionPrerequisite{Label: "tmux", Detail: "tmux not found on PATH. Install tmux on the machine running Ocman."}
	if path, err := exec.LookPath("tmux"); err == nil {
		tmux.OK, tmux.Detail = true, path
	}
	out.Ready, out.Prerequisites = check.OK && tmux.OK, []platforms.ConnectionPrerequisite{check, tmux}
	return out, nil
}
