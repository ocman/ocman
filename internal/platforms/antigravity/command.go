package antigravity

import (
	"path/filepath"

	acpexec "github.com/ocman/ocman/internal/platforms/acp"
	acpbackend "github.com/ocman/ocman/internal/platforms/acp/backend"
	acpexecution "github.com/ocman/ocman/internal/platforms/acp/execution"
	antigravitycatalog "github.com/ocman/ocman/internal/platforms/antigravity/catalog"
	antigravityhistory "github.com/ocman/ocman/internal/platforms/antigravity/history"
)

func RunProviderCommand(args []string) bool { return providerCommand().Run(args) }

func providerCommand() acpexecution.Command {
	return acpexecution.Command{Agent: agent(), CLI: "agy"}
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
