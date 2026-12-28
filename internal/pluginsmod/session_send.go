package pluginsmod

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"strings"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	plugins "github.com/ocman/ocman/sdk/protocol"
)

func (m *Module) sendSession(ctx context.Context, pluginID string, params plugins.SessionSendParams, operationID string) (id string, sendErr error) {
	if m.plugins == nil || m.deps.Adapter == nil || m.deps.Enqueue == nil {
		return "", plugins.ErrUnavailable
	}
	row, err := strconv.ParseInt(strings.TrimPrefix(params.After, sessionOutboxPrefix), 10, 64)
	if err != nil || row <= 0 || params.After != sessionOutboxOperation(row) {
		return "", &plugins.WireError{Category: plugins.ErrorInvalidArgument}
	}
	var platformID, sessionID, completedOperation, failure string
	err = m.plugins.db.QueryRowContext(ctx, `SELECT platform_id,session_id,operation_id,error FROM plugin_session_outbox WHERE id=? AND plugin_id=?`, row, pluginID).Scan(&platformID, &sessionID, &completedOperation, &failure)
	if errors.Is(err, sql.ErrNoRows) {
		return "", &plugins.WireError{Category: plugins.ErrorPermissionDenied}
	}
	if err != nil {
		return "", plugins.ErrUnavailable
	}
	owner, linked, err := m.plugins.GetPluginSessionPlugin(ctx, platformID, sessionID)
	if err != nil || !linked || owner != pluginID {
		return "", &plugins.WireError{Category: plugins.ErrorPermissionDenied}
	}
	// One durable claim per completed turn also fences concurrent callers using
	// different operation IDs. The fingerprint rejects changed IDs or prompts.
	receipt := "followup:" + params.After
	stored, claimed, err := m.plugins.reserveSessionRun(ctx, pluginID, receipt, "send:"+operationID, plugins.SessionRunParams{Prompt: params.Prompt})
	if err != nil {
		return "", err
	}
	if !claimed {
		return m.pluginWireSession(ctx, platformID, stored)
	}
	defer func() {
		if err := m.plugins.finishSessionRun(ctx, pluginID, receipt, sessionID, sendErr); err != nil {
			id, sendErr = "", err
		}
	}()
	var newer bool
	if err := m.plugins.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM plugin_session_outbox WHERE plugin_id=? AND platform_id=? AND session_id=? AND id>?)`, pluginID, platformID, sessionID, row).Scan(&newer); err != nil {
		return "", plugins.ErrUnavailable
	}
	if newer {
		return "", &plugins.WireError{Category: plugins.ErrorConflict}
	}
	// Validate the turn on the execution running the conversation now; the
	// send itself and the returned identity stay on the public session.
	b, err := m.binding(ctx, platformID, sessionID)
	if err != nil {
		return "", plugins.ErrUnavailable
	}
	adapter, ok := m.deps.Adapter(ctx, b.Platform, b.Session)
	if !ok {
		return "", plugins.ErrUnavailable
	}
	detail, err := adapter.Session(ctx, b.Session, conversationFetchLimit, 0)
	if err != nil || detail == nil || detail.Session == nil {
		return "", plugins.ErrUnavailable
	}
	latest, text := db.LatestAssistantTextVerbatim(detail.Messages, detail.Parts)
	if failure != "" && len(detail.Messages) > 0 {
		// A failed turn may have no text, or end at its unanswered prompt.
		latest = detail.Messages[len(detail.Messages)-1].ID
	}
	if !conversationReplyReady(detail.Session.Status) || text == "" && failure == "" || latest == "" || !strings.HasSuffix(completedOperation, ":"+latest) {
		return "", &plugins.WireError{Category: plugins.ErrorConflict}
	}
	if lifecycle, ok := adapter.(platforms.LifecycleReader); ok {
		state, err := lifecycle.SessionLifecycle(ctx, b.Session)
		if err != nil || state == nil {
			return "", plugins.ErrUnavailable
		}
		if !conversationReplyReady(state.Status) || state.LatestMessageID != latest || state.LatestMessageRole != "assistant" && failure == "" {
			return "", &plugins.WireError{Category: plugins.ErrorConflict}
		}
	}
	if err := m.plugins.PluginSessionBacklogFull(ctx, pluginID); err != nil {
		return "", plugins.ErrUnavailable
	}
	// Retain the session's existing creation identity and all pinned selections.
	// Never create a session, reset permissions or send through another owner.
	m.stopSessionPreview(platformID, sessionID)
	var previous map[string]struct{}
	if params.Stream {
		// Live inbox events may re-emit the recent transcript, including the
		// previous user prompt. It must not count as the start of this turn.
		previous = make(map[string]struct{}, len(detail.Messages))
		for _, message := range detail.Messages {
			previous[message.ID] = struct{}{}
		}
	}
	stopPreview := m.watchSessionPreview(ctx, pluginID, platformID, sessionID, previous, params.Stream)
	if err := m.deps.Enqueue(ctx, platformID, false, platforms.SendMessageRequest{SessionID: sessionID, Message: params.Prompt, PreserveSelections: true}); err != nil {
		stopPreview()
		return "", err
	}
	return m.pluginWireSession(ctx, platformID, sessionID)
}
