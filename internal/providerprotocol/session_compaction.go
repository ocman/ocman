package providerprotocol

import "github.com/ocman/ocman/internal/sessioncompaction"

const EventSessionCompaction = "ocman.session.compaction"

type SessionCompactionEvent struct {
	SessionID string `json:"sessionID"`
	sessioncompaction.Patch
}
