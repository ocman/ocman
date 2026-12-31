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
	// Configure optionally selects a resolved model in an open session. By
	// default it sets the "model" option.
	Configure func(ctx context.Context, c *acpexec.Client, sessionID, model string) error
	// Ready optionally waits, for a bounded time, until a session that was just
	// opened for a turn accepts the resolved model, or a prompt if it is empty.
	// It reports nothing: the agent refuses the turn itself if it is not ready.
	Ready func(ctx context.Context, c *acpexec.Client, sessionID, model string)
	// CancelledIsFailure marks an agent that also answers a failed prompt as
	// cancelled. Such an answer the user did not ask for is a StoppedError.
	CancelledIsFailure bool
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
	// Check optionally refuses a session before a turn opens it, for an agent
	// whose load does not refuse it. Busy and Missing recognize its errors.
	Check func(root, id string) error
	// Recheck optionally repeats Check while the session is open in the process
	// with this ID, up to right before the prompt, because Check cannot stop another program from opening the
	// session meanwhile. That process and its children do not count.
	Recheck func(root, id string, pid int) error
	// End optionally recognizes the first update after the replayed history.
	End func(acp.SessionNotification) bool
	// ListedOnly marks an agent whose session/load creates a session it does
	// not have, as in acpexec.HistoryConfig.
	ListedOnly bool
	// Read optionally reads the agent's own record of a session, for agents
	// whose replay leaves content out. It then replaces what session/load
	// replays, and must number messages as the live updates do. It returns
	// fs.ErrNotExist for a session without a record.
	Read func(ctx context.Context, root, id string) (Stored, error)
	// Unsaved marks an agent that records a session only from its first prompt.
	// A new session then stays open until it has a record. It needs Read.
	Unsaved bool
	// Update optionally changes a live update before it is shown, and reports
	// whether to show it. An agent whose messages do not match its record can so
	// drop their IDs, or leave out the conversation of a subagent.
	Update func(acp.SessionNotification) (acp.SessionUpdate, bool)
}

// Stored is an agent's own record of a session.
type Stored struct {
	*acpexec.ReplayConverter
	// Failure is why the last turn failed, for agents that answer a failed
	// prompt as if it finished. The user sees it.
	Failure string
	// FailureID tells that failure from an earlier one, which is still the last
	// in the record after a prompt that the agent answered without recording it.
	FailureID string
}

// PartialConfigError reports a refused model change of which an earlier step was
// applied, so the session's model is no longer the one before it.
type PartialConfigError struct{ Err error }

func (e *PartialConfigError) Error() string { return e.Err.Error() }
func (e *PartialConfigError) Unwrap() error { return e.Err }

// StoppedError reports a turn that the agent ended without finishing it.
type StoppedError struct {
	// Message is the last text the agent showed, which can quote the prompt.
	Message string
}

func (*StoppedError) Error() string { return "the agent stopped the turn" }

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
