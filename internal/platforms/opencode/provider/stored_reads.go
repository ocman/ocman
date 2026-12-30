package opencode

import (
	"context"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
)

func (a *Adapter) StoredReadConfig(directory string) *platforms.ConversationHead {
	return &platforms.ConversationHead{Pricing: a.pricing, DirectoryDefaults: true}
}

// EnrichStoredSessions reads only managed-port and SSE observation caches, not
// OpenCode's session/message tables. Parent evidence comes from statev2.
func (a *Adapter) EnrichStoredSessions(ctx context.Context, rows []db.Session, parents map[string]string) error {
	ports := a.rt.DiscoverOpenCodePortsContext(ctx)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	permissions, questions := a.prompts.pendingSessionIDs()
	permissions = platforms.BubblePromptSessions(permissions, parents)
	questions = platforms.BubblePromptSessions(questions, parents)
	// Finding a port resolves symlinks, and many sessions share a directory.
	byDirectory := map[string]string{}
	for i := range rows {
		row := &rows[i]
		port, ok := byDirectory[row.Directory]
		if !ok {
			port = a.rt.portForDirectory(ports, row.Directory)
			byDirectory[row.Directory] = port
		}
		row.Status = a.settleStatusOnPort(row.ID, port, row.Status)
		row.Notice = a.sessionNoticeOnPort(row.ID, port)
		row.LiveConnection = port != ""
		row.PendingPermission, row.PendingQuestion = permissions[row.ID], questions[row.ID]
	}
	return a.enrichStoredHalts(ctx, rows, parents)
}
