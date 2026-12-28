package pluginsmod

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	log "github.com/sirupsen/logrus"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/sessionfailure"
	plugins "github.com/ocman/ocman/sdk/protocol"
)

// unansweredFailureDelay is how old a failure without an assistant message must
// be before it ends the turn: that message can still be on its way.
const unansweredFailureDelay = 5 * time.Second

func migratePluginSessionError(tx *sql.Tx) error {
	_, err := tx.Exec(`ALTER TABLE plugin_session_outbox ADD COLUMN error TEXT NOT NULL DEFAULT ''`)
	return err
}

// endedTurn is one turn to record, keyed by the message that ended it.
type endedTurn struct {
	message db.Message
	sessionTurn
}

// endedTurns returns the newest reply, marked failed when the session's error
// belongs to it, and the newest prompt when it failed without any reply.
func (m *Module) endedTurns(ctx context.Context, platformID, sessionID string, detail *platforms.SessionDetail, reply endedTurn) []endedTurn {
	if len(detail.Messages) == 0 {
		return []endedTurn{reply}
	}
	last := detail.Messages[len(detail.Messages)-1]
	if last.ID == reply.message.ID {
		reply.failure = m.failedTurn(ctx, platformID, sessionID, detail.Session.Status, last)
		return []endedTurn{reply}
	}
	var data db.MessageData
	if json.Unmarshal(last.Data, &data) != nil || data.Role != "user" {
		return []endedTurn{reply}
	}
	failure := m.recordedFailure(ctx, platformID, sessionID, last.TimeCreated)
	if failure.Message == "" || time.Since(time.UnixMilli(failure.OccurredAt)) < unansweredFailureDelay {
		return []endedTurn{reply}
	}
	return []endedTurn{reply, {message: last, sessionTurn: sessionTurn{failure: plugins.SessionErrorText(failure.Message)}}}
}

// failedTurn returns why the turn that ended with the session's newest message
// failed, or empty. A turn someone stopped did not fail.
func (m *Module) failedTurn(ctx context.Context, platformID, sessionID string, status db.SessionStatus, last db.Message) string {
	if status != db.StatusError {
		return ""
	}
	reason, aborted := sessionfailure.FromMessage(last.Data)
	if aborted {
		return ""
	}
	for _, text := range []string{reason, m.recordedFailure(ctx, platformID, sessionID, last.TimeCreated).Message} {
		if text = plugins.SessionErrorText(text); text != "" {
			return text
		}
	}
	return sessionfailure.Unexplained
}

// recordedFailure is the newest failure stored beside the transcript since a
// message was created.
func (m *Module) recordedFailure(ctx context.Context, platformID, sessionID string, after int64) sessionfailure.Failure {
	if m.deps.TurnFailures == nil || after <= 0 {
		return sessionfailure.Failure{}
	}
	failures, err := m.deps.TurnFailures(ctx, platformID, sessionID, after)
	if err != nil {
		log.WithError(err).WithField("session_id", sessionID).Warn("reading recorded turn failures")
	}
	if err != nil || len(failures) == 0 {
		return sessionfailure.Failure{}
	}
	return failures[len(failures)-1]
}

// deliverable reports whether the plugin can receive the turn. A turn without
// text needs session 1.11, and an old one is not news: a plugin that upgrades
// must not receive every failure its earlier version could not represent.
func (m *Module) deliverable(ctx context.Context, pluginID string, detail *platforms.SessionDetail, turn endedTurn) bool {
	if turn.text != "" {
		return true
	}
	if turn.failure == "" || !m.sessionCallbackAllowed(ctx, pluginID, plugins.SessionErrorAllowed) {
		return false
	}
	ended := turn.message.TimeCreated
	if ended == 0 {
		ended = detail.Session.TimeUpdated // live transcripts can omit message times
	}
	return ended == 0 || time.Since(time.UnixMilli(ended)) < recentSessionWindow
}

// skipUndeliverableFailure settles a failure without text when the plugin was
// downgraded below 1.11 after it was recorded. Retrying cannot succeed, and a
// dead letter would block the session's later turns.
func (m *Module) skipUndeliverableFailure(ctx context.Context, completion PluginSessionCompletion) (bool, error) {
	if completion.Text != "" || completion.Error == "" {
		return false, nil
	}
	unsupported := false
	err := m.sessionCallbackAuthorization(ctx, completion.PluginID, func(d plugins.Description, grants []string) error {
		if err := plugins.SessionAllowed(d, grants); err != nil {
			return err
		}
		unsupported = plugins.SessionErrorAllowed(d, grants) != nil
		return nil
	})
	if err != nil || !unsupported {
		return false, nil // normal delivery reports or retries this
	}
	result, err := m.plugins.db.ExecContext(ctx, `UPDATE plugin_session_outbox
		SET status='done',last_error='the plugin does not support failed turns',updated_at=?
		WHERE id=? AND status='pending' AND text='' AND error<>''`, time.Now().UnixMilli(), completion.ID)
	if err != nil {
		return false, errors.New("settling an undeliverable failed turn")
	}
	n, err := result.RowsAffected()
	return n == 1, err
}
