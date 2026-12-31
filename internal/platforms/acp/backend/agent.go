package acpbackend

import (
	"context"
	"io"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	acpexec "github.com/ocman/ocman/internal/platforms/acp"
)

// Agent describes the ACP agent one backend drives.
type Agent struct {
	ID   string // platform ID
	Name string // display name used in messages
	// LivePrefix starts the temporary IDs of messages that native history has
	// not stored yet.
	LivePrefix string
	Command    func(Options) acpexec.Command
	Catalog    Catalog
	// OpenHistory opens the native history under root, which outlives turns.
	OpenHistory func(root string) (History, error)
}

// Catalog lists the agent's models without starting a session.
type Catalog interface {
	DirectoryCatalog(ctx context.Context, cli string) (*platforms.DirectoryCatalog, error)
	// ResolveModel maps a composer selection to the model ID the agent accepts.
	ResolveModel(ctx context.Context, cli, model, level string) (string, error)
}

// History reads the agent's stored conversations.
type History interface {
	HistorySnapshot(ctx context.Context, id string) (*db.HistorySnapshot, error)
	io.Closer
}
