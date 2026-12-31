package acpbackend

import (
	"context"
	"io"

	acp "github.com/coder/acp-go-sdk"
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
	// Env is the complete child environment; nil inherits the supervisor's.
	Env func(Options) []string
	// Prepare optionally runs on each new agent process before it is used, for
	// example to select the agent's saved sign-in.
	Prepare func(context.Context, *acpexec.Client) error
	// Failure optionally gives a short reason for a failed prompt, which the
	// user sees in the conversation. It is empty when there is nothing to show.
	// Errors can quote the prompt, so it must not pass them on unread.
	Failure func(error) string
	// OpenHistory opens the native history under root, which outlives turns.
	// Unused with Replay.
	OpenHistory func(root string) (History, error)
	Replay      *Replay
}

// Replay marks an agent whose history is exactly what session/load replays and
// that lets one process hold a session. Its live messages get the IDs that
// ingestion will store, and the session is closed after its creation and after
// each turn so that ingestion, or the agent's own CLI, can open it.
type Replay struct {
	// Origin reads the message ID and time an agent reports outside the
	// standard fields, as in acpexec.HistoryConfig.
	Origin func(acp.SessionNotification) (messageID string, created int64)
	// Busy recognizes the refusal for a session open in another process.
	Busy func(error) bool
	// Missing recognizes the refusal for a session that no longer exists.
	Missing func(error) bool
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
