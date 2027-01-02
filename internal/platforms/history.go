package platforms

import (
	"context"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/historyjournal"
)

// HistoryIdentity describes a physical, owner-local history source. It does not
// identify a running supervisor, model provider, or network credential.
type HistoryIdentity struct {
	Platform  string
	SourceKey string
	Name      string
}

// HistoryReader is optional. Unlike UI session lists, its inventory must include
// every retained session, including completed children and hidden helpers. A
// failed or partial inventory must return an error, never a successful empty list.
// Snapshots must be internally consistent and contain all messages and parts.
// A session removed before its snapshot is read returns ErrNotFound. Ingestion
// must still confirm absence with a complete inventory before marking deletion.
// These reads must not launch agents, acknowledge turns, or publish lifecycle events.
// A reader is bound to one physical identity for its lifetime; changing source
// configuration requires replacing the reader and its worker, never rebinding it.
// HistoryChange is one durable source change to one session. Seq is the
// source's per-session sequence. MessageIDs names the messages to read; an
// empty list with neither flag set is a metadata-only change.
type HistoryChange struct {
	SessionID  string
	Seq        int64
	MessageIDs []string
	Resync     bool // touched an unknown range of messages; reread the session
	Deleted    bool
}

// HistoryFeed is optional on a HistoryReader whose source publishes durable
// changes. Sequences is a cheap content-free inventory used to catch up after
// downtime; Watch streams live changes until the source disconnects, calling
// connected once the stream is established and before any change it delivers.
type HistoryFeed interface {
	HistorySequences(context.Context) (map[string]int64, error)
	HistoryMessages(ctx context.Context, sessionID string, messageIDs []string) (*db.HistorySnapshot, error)
	WatchHistory(ctx context.Context, connected func(), change func(HistoryChange)) error
}

// HistorySequenceReader is optional on a HistoryFeed. It reads one session's
// durable sequence without listing and resolving every session in the source.
// ok is false when the session has no recorded events or is not listed.
type HistorySequenceReader interface {
	HistorySequence(ctx context.Context, sessionID string) (seq int64, ok bool, err error)
}

// HistoryJournal is optional on a HistoryReader whose source has no durable
// feed but whose hooks append transcript-change records (historyjournal) in
// every session. Ingestion follows the journal instead of polling.
type HistoryJournal interface {
	HistoryJournalDir() string
}

// HistoryJournalReader resolves hook records inside the owning integration.
// Session references are canonical; an empty Session requests a source-wide
// refresh when a hook cannot yet be associated with one retained session.
// Entry offsets and opaque provider payloads retain their source representation.
type HistoryJournalReader interface {
	HistoryJournalEntries(context.Context, string, int64, int) ([]historyjournal.Entry, error)
}

type HistoryReader interface {
	HistoryIdentity(context.Context) (HistoryIdentity, error)
	HistoryInventory(context.Context) ([]db.HistoryEntry, error)
	HistorySnapshot(context.Context, string) (*db.HistorySnapshot, error)
}

// HistoryRecentReader is optional on a HistoryReader whose complete inventory is
// expensive. It updates the last complete inventory with the changes found since,
// and takes a complete one when that is due. With complete false the entries never
// leave out a session the last complete inventory listed, but a removed session
// may still be listed and a change that the source does not report as recent may be
// missing. Callers must take HistoryInventory before treating a session as absent.
// Return ErrUnsupported when every inventory is complete.
type HistoryRecentReader interface {
	HistoryRecentInventory(context.Context) (entries []db.HistoryEntry, complete bool, err error)
}

// HistoryPresenceReader checks one ID against the same source as HistoryReader.
// A false result with no error confirms absence from that source. Return
// ErrUnsupported when the check requires a complete inventory instead.
type HistoryPresenceReader interface {
	HistorySessionExists(context.Context, string) (bool, error)
}

// HistoryFamilyReader discovers a session and its native descendants without
// inventorying unrelated sessions. It is not an authoritative deletion inventory.
type HistoryFamilyReader interface {
	HistoryFamilyInventory(context.Context, string) ([]db.HistoryEntry, error)
}

// HistoryDeltaReader resumes an append-only transcript at an opaque cursor.
// An empty cursor requests a full snapshot. A replaced/truncated source must
// return a full snapshot instead of silently skipping history.
type HistoryDeltaReader interface {
	HistoryDelta(context.Context, string, string) (*db.HistorySnapshot, error)
}

// HistoryCommitObserver may reclaim transient source views only after ingestion
// has durably stored the supplied snapshot. Partial receipts cover only the
// messages and parts they contain, not the entire source conversation.
type HistoryCommitObserver interface {
	HistoryCommitted(context.Context, string, *db.HistorySnapshot) error
}

// HistoryStateStore reads and writes per-source bookkeeping in Ocman's
// canonical SQLite history store (statev2.source_state).
type HistoryStateStore interface {
	Get(ctx context.Context, key string) (string, error)
	Set(ctx context.Context, key, value string) error
}

// HistoryStateBinder receives a handle to the source's SQLite bookkeeping
// store when conversation ingestion registers the reader.
type HistoryStateBinder interface {
	BindHistoryState(HistoryStateStore)
}
