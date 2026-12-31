package junie

import (
	"os"
	"slices"
	"strings"

	"github.com/ocman/ocman/internal/platforms"
	acpexec "github.com/ocman/ocman/internal/platforms/acp"
	acpbackend "github.com/ocman/ocman/internal/platforms/acp/backend"
	acpexecution "github.com/ocman/ocman/internal/platforms/acp/execution"
)

func RunProviderCommand(args []string) bool { return providerCommand().Run(args) }

func providerCommand() acpexecution.Command {
	return acpexecution.Command{Agent: agent(), CLI: "junie"}
}

// agent describes Junie to the shared backend, which uses the user's own home.
// Junie uses the saved sign-in by itself; its only ACP sign-in opens a browser.
func agent() acpbackend.Agent {
	return acpbackend.Agent{
		ID: ID, Name: platforms.DisplayName(ID), Catalog: newModelCatalog("", "", ""),
		Command:            func(o acpbackend.Options) acpexec.Command { return turnCommand(o.CLI) },
		Env:                func(o acpbackend.Options) []string { return childEnv(o.Root) },
		Failure:            failure,
		Configure:          configure,
		Ready:              awaitModel,
		CancelledIsFailure: true,
		Replay: &acpbackend.Replay{Origin: origin, Check: checkOpen, Busy: openElsewhere, Missing: notFound,
			End: historyEnd},
	}
}

// readCommand serves history and the model list, which run nothing.
func readCommand(cli string) acpexec.Command {
	return acpexec.Command{Executable: cli, Args: []string{"--acp=true", "--skip-update-check"}}
}

// turnCommand trusts every project, so its own hooks and MCP servers can run.
// Junie would otherwise ask each time it opens a session.
func turnCommand(cli string) acpexec.Command {
	c := readCommand(cli)
	c.Args = append(c.Args, "--trust-project")
	return c
}

// childEnv names the Junie home explicitly, because the tmux server that hosts
// the supervisor can have an older environment than Ocman. Nothing else is
// overridden, so the user's own settings apply.
func childEnv(home string) []string {
	env := slices.DeleteFunc(os.Environ(), func(v string) bool { return strings.HasPrefix(v, "JUNIE_HOME=") })
	return append(env, "JUNIE_HOME="+home)
}
