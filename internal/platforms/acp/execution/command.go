package acpexecution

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

	acpbackend "github.com/ocman/ocman/internal/platforms/acp/backend"
)

// Command is `ocman provider <id>`, the supervisor process of one agent. Its
// flags are named after the agent's executable, CLI.
type Command struct {
	Agent acpbackend.Agent
	CLI   string
}

// Args are the flags that Config.Args passes to the supervisor.
func (c Command) Args(cli, root, stateDir string) []string {
	return []string{"--" + c.CLI, cli, "--" + c.CLI + "-root", root, "--" + c.CLI + "-state", stateDir}
}

// Run serves args if they name this command, and reports whether they did.
func (c Command) Run(args []string) bool {
	if len(args) < 2 || args[0] != "provider" || args[1] != c.Agent.ID {
		return false
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	if err := c.Serve(ctx, args[2:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	return true
}

// Serve runs the supervisor until ctx ends. It starts no agent by itself.
func (c Command) Serve(ctx context.Context, args []string) error {
	opts := acpbackend.Options{Agent: c.Agent}
	name := "provider " + c.Agent.ID
	var socket string
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	opts.MCP.BindFlags(fs, c.Agent.ID)
	fs.StringVar(&socket, "socket", "", "private Unix socket path")
	fs.StringVar(&opts.Spool, "spool", "", "unused; accepted because the launcher passes it")
	fs.StringVar(&opts.Dir, "repo", "", "native execution root")
	fs.StringVar(&opts.CLI, c.CLI, c.CLI, "installed "+c.Agent.Name+" CLI")
	fs.StringVar(&opts.Root, c.CLI+"-root", "", "absolute "+c.Agent.Name+" data directory")
	fs.StringVar(&opts.StateDir, c.CLI+"-state", "", "absolute private Ocman state directory")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 || !filepath.IsAbs(socket) || !filepath.IsAbs(opts.Spool) ||
		!filepath.IsAbs(opts.Dir) || !filepath.IsAbs(opts.Root) || !filepath.IsAbs(opts.StateDir) {
		return errors.New(name + " requires absolute socket, spool, workspace, state and native paths")
	}
	probe, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	version := exec.CommandContext(probe, opts.CLI, "--version")
	if c.Agent.Env != nil {
		version.Env = c.Agent.Env(opts) // a CLI can open its home even for this
	}
	out, err := version.Output()
	if err != nil {
		return fmt.Errorf("checking %s CLI version: %w", c.Agent.Name, err)
	}
	opts.Version = strings.TrimSpace(string(out))
	if opts.Version == "" {
		return fmt.Errorf("no version reported by the %s CLI", c.Agent.Name)
	}
	return acpbackend.Run(ctx, opts, socket)
}
