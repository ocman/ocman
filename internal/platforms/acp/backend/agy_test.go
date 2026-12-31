package acpbackend

import (
	"path/filepath"

	acpexec "github.com/ocman/ocman/internal/platforms/acp"
	antigravitycatalog "github.com/ocman/ocman/internal/platforms/antigravity/catalog"
	antigravityhistory "github.com/ocman/ocman/internal/platforms/antigravity/history"
)

const platformID = "antigravity"

// agyAgent matches the agent internal/platforms/antigravity configures, whose
// native history lags behind its turns.
func agyAgent() Agent {
	return Agent{ID: platformID, Name: "Antigravity", LivePrefix: "agy-live-", Catalog: new(antigravitycatalog.ModelCatalog),
		Command: func(o Options) acpexec.Command {
			return acpexec.Command{Executable: o.CLI, Args: []string{"acp", "--gemini-dir", filepath.Dir(o.Root), "--app-data-dir", filepath.Base(o.Root)}}
		},
		OpenHistory: func(root string) (History, error) { return antigravityhistory.NewIndex(root) },
	}
}
