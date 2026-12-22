package antigravity

import (
	"context"
	"errors"
	"os/exec"
	"strings"
	"time"
	"unicode"

	"github.com/ocman/ocman/internal/platforms"
)

const connectionMessage = "Uses the current agy sign-in on the machine running Ocman. Ocman cannot verify or isolate that account. Run agy and sign in there before starting a session."

var _ platforms.ConnectionInspector = (*Platform)(nil)

type connectionProbe struct {
	lookPath          func(string) (string, error)
	readVersionOutput func(context.Context, string) ([]byte, error)
}

func nativeConnectionProbe() connectionProbe {
	return connectionProbe{lookPath: exec.LookPath, readVersionOutput: runVersionCommand}
}

// InspectConfiguration checks the owner's prerequisites before a connection is
// composed. It never starts a supervisor, ACP session or model request.
func InspectConfiguration(ctx context.Context) (platforms.ConnectionInspection, error) {
	return nativeConnectionProbe().inspect(ctx, "agy")
}

// InspectConnection reports only what can be verified locally: the CLI the
// supervisor launches, its version and tmux. agy cannot pin an account, so
// the result never claims an account or isolation.
func (p *Platform) InspectConnection(ctx context.Context) (platforms.ConnectionInspection, error) {
	return p.inspectConnection(ctx, nativeConnectionProbe())
}

func (p *Platform) inspectConnection(ctx context.Context, probe connectionProbe) (platforms.ConnectionInspection, error) {
	if p.runtime == nil {
		return platforms.ConnectionInspection{Message: "Antigravity execution is unavailable for read-only history."}, nil
	}
	return probe.inspect(ctx, p.runtime.cli)
}

func (probe connectionProbe) inspect(ctx context.Context, cli string) (platforms.ConnectionInspection, error) {
	out := platforms.ConnectionInspection{Message: connectionMessage}
	agy := platforms.ConnectionPrerequisite{Label: "Antigravity CLI", Detail: "agy not found on PATH. Install it from https://antigravity.google/cli."}
	if path, err := probe.lookPath(cli); err == nil {
		agy.Detail = path
		version, err := probe.cliVersion(ctx, path)
		if ctx.Err() != nil {
			return platforms.ConnectionInspection{}, ctx.Err()
		}
		if err != nil || version == "" {
			agy.Detail = "agy --version failed. Check the installed CLI."
		} else {
			agy.OK, out.NativeVersion = true, version
			agy.Detail = "agy " + version
		}
	}
	tmux := platforms.ConnectionPrerequisite{Label: "tmux", Detail: "tmux not found on PATH. Install tmux on the machine running Ocman."}
	if path, err := probe.lookPath("tmux"); err == nil {
		tmux.OK, tmux.Detail = true, path
	}
	out.Prerequisites = []platforms.ConnectionPrerequisite{agy, tmux}
	out.Ready = agy.OK && tmux.OK
	return out, nil
}

func (probe connectionProbe) cliVersion(ctx context.Context, cli string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	data, err := probe.readVersionOutput(ctx, cli)
	if err != nil {
		return "", err
	}
	line, _, _ := strings.Cut(strings.TrimSpace(string(data)), "\n")
	line = strings.TrimSpace(line)
	if len(line) > 64 || strings.ContainsFunc(line, unicode.IsControl) {
		return "", errors.New("unrecognized agy version output")
	}
	return line, nil
}

func runVersionCommand(ctx context.Context, cli string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, cli, "--version")
	cmd.WaitDelay = time.Second
	return cmd.Output()
}

var _ platforms.ModelCatalogRefresher = (*Platform)(nil)

// RefreshModelCatalog drops the cached `agy models` list on an explicit
// connection check, so models of a new sign-in appear without restarting.
func (p *Platform) RefreshModelCatalog() { p.catalog.Invalidate() }
