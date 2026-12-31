package antigravity

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	acpexec "github.com/ocman/ocman/internal/platforms/acp"
	acpbackend "github.com/ocman/ocman/internal/platforms/acp/backend"
	antigravitycatalog "github.com/ocman/ocman/internal/platforms/antigravity/catalog"
	antigravityhistory "github.com/ocman/ocman/internal/platforms/antigravity/history"
)

func RunProviderCommand(args []string) bool {
	if len(args) < 2 || args[0] != "provider" || args[1] != ID {
		return false
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	if err := runProvider(ctx, args[2:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	return true
}

func runProvider(ctx context.Context, args []string) error {
	opts := acpbackend.Options{Agent: agent()}
	var socket string
	fs := flag.NewFlagSet("provider antigravity", flag.ContinueOnError)
	opts.MCP.BindFlags(fs, ID)
	fs.StringVar(&socket, "socket", "", "private Unix socket path")
	fs.StringVar(&opts.Spool, "spool", "", "unused; accepted because the launcher passes it")
	fs.StringVar(&opts.Dir, "repo", "", "native execution root")
	fs.StringVar(&opts.CLI, "agy", "agy", "installed Antigravity CLI")
	fs.StringVar(&opts.Root, "agy-root", "", "absolute Antigravity data directory")
	fs.StringVar(&opts.StateDir, "agy-state", "", "absolute private Ocman state directory")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 || !filepath.IsAbs(socket) || !filepath.IsAbs(opts.Spool) ||
		!filepath.IsAbs(opts.Dir) || !filepath.IsAbs(opts.Root) || !filepath.IsAbs(opts.StateDir) {
		return errors.New("provider antigravity requires absolute socket, spool, workspace, state and native paths")
	}
	probe, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(probe, opts.CLI, "--version").Output()
	if err != nil {
		return fmt.Errorf("checking Antigravity CLI version: %w", err)
	}
	opts.Version = strings.TrimSpace(string(out))
	if opts.Version == "" {
		return errors.New("no version reported by the Antigravity CLI")
	}
	return acpbackend.Run(ctx, opts, socket)
}

// agent describes agy to the shared backend. Standalone agy must not use the
// backend's root: agy does not enforce writer exclusivity.
func agent() acpbackend.Agent {
	return acpbackend.Agent{
		ID: ID, Name: "Antigravity", LivePrefix: "agy-live-", Catalog: new(antigravitycatalog.ModelCatalog),
		Command: func(o acpbackend.Options) acpexec.Command {
			// app-data-dir is relative to gemini-dir.
			return acpexec.Command{Executable: o.CLI, Args: []string{
				"acp", "--gemini-dir", filepath.Dir(o.Root), "--app-data-dir", filepath.Base(o.Root)}}
		},
		OpenHistory: func(root string) (acpbackend.History, error) { return antigravityhistory.NewIndex(root) },
	}
}
