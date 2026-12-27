package state

import (
	"database/sql"
	"strings"
)

// QueuedByAgent marks a follow-up queued through the sessions MCP tool by a
// client that did not identify its session.
const QueuedByAgent = "mcp"

// QueuedByAgentSession marks a follow-up queued through the sessions MCP tool
// by the verified calling session.
func QueuedByAgentSession(sessionID string) string { return QueuedByAgent + ":" + sessionID }

// IsAgentQueued reports whether a QueuedBy value names an agent.
func IsAgentQueued(queuedBy string) bool {
	return queuedBy == QueuedByAgent || strings.HasPrefix(queuedBy, QueuedByAgent+":")
}

func migrateQueueProvenance(tx *sql.Tx) error {
	return addQueueColumn(tx, "queued_by", "TEXT NOT NULL DEFAULT ''")
}
