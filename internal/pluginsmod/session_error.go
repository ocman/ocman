package pluginsmod

import (
	"cmp"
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

// quotaFailure stands in for the reason when ocman aborted a turn its provider
// had parked on a quota: the stored message then only says it was aborted.
const quotaFailure = "The model provider ran out of quota."

func migratePluginSessionError(tx *sql.Tx) error {
	_, err := tx.Exec(`ALTER TABLE plugin_session_outbox ADD COLUMN error TEXT NOT NULL DEFAULT ''`)
	return err
}

// endedTurn is one turn to record, keyed by the message that ended it.
type endedTurn struct {
	message db.Message
	quota   bool  // a provider quota ended the turn
	endedAt int64 // when known; else the message's creation stands in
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
		reply.failure = m.failedTurn(ctx, platformID, sessionID, detail.Session.Status, reply)
		return []endedTurn{reply}
	}
	var data db.MessageData
	if json.Unmarshal(last.Data, &data) != nil || data.Role != "user" {
		return []endedTurn{reply}
	}
	// The session's status now describes the prompt, so only the reply's own
	// error can say that it failed.
	replyFailure, aborted := sessionfailure.FromMessage(reply.message.Data)
	if aborted {
		replyFailure = ""
	}
	if replyFailure == "" && reply.quota {
		replyFailure = quotaFailure
	}
	failure := m.recordedFailure(ctx, platformID, sessionID, last.TimeCreated)
	if failure.Message == "" {
		reply.failure = plugins.SessionErrorText(replyFailure)
		return []endedTurn{reply}
	}
	// The prompt failed too, so a failed reply is no longer the outcome.
	turns := []endedTurn{reply}
	if replyFailure != "" {
		turns = nil
	}
	if time.Since(time.UnixMilli(failure.OccurredAt)) < unansweredFailureDelay {
		return turns
	}
	return append(turns, endedTurn{message: last, endedAt: failure.OccurredAt, sessionTurn: sessionTurn{failure: plugins.SessionErrorText(failure.Message)}})
}

// replySuperseded reports a receipt for a prompt after the reply. Only a failed
// prompt has one, and it lets the prune delete the reply's own receipt, so the
// reply must not be appended again.
func (m *Module) replySuperseded(ctx context.Context, adapter platforms.Platform, pluginID, sessionID string, detail *platforms.SessionDetail, messageID string) (bool, error) {
	prefix := ""
	for i := len(detail.Messages) - 1; i >= 0 && detail.Messages[i].ID != messageID; i-- {
		if prefix == "" {
			var err error
			if prefix, err = pluginSessionReference(ctx, adapter, sessionID); err != nil {
				return false, err
			}
		}
		if recorded, err := m.plugins.HasPluginSessionCompletion(ctx, pluginID, prefix+":"+detail.Messages[i].ID); err != nil || recorded {
			return recorded, err
		}
	}
	return false, nil
}

// failedTurn returns why the turn that ended with the session's newest message
// failed, or empty. A turn someone stopped did not fail.
func (m *Module) failedTurn(ctx context.Context, platformID, sessionID string, status db.SessionStatus, turn endedTurn) string {
	reason, aborted := sessionfailure.FromMessage(turn.message.Data)
	if aborted && turn.quota {
		return quotaFailure
	}
	if aborted || status != db.StatusError {
		return ""
	}
	if reason == "" || reason == sessionfailure.Unexplained {
		reason = m.recordedFailure(ctx, platformID, sessionID, turn.message.TimeCreated).Message
	}
	return cmp.Or(plugins.SessionErrorText(reason), sessionfailure.Unexplained)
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
// text needs session 1.11. A paused plugin still gets the row, like any other
// turn: delivery waits until it is enabled again. An old failure is not news: a plugin that upgrades
// must not receive every failure its earlier version could not represent.
func (m *Module) deliverable(ctx context.Context, pluginID string, detail *platforms.SessionDetail, turn endedTurn) bool {
	if turn.text != "" {
		return true
	}
	if turn.failure == "" || m.failuresUnsupported(ctx, pluginID) {
		return false
	}
	var data struct {
		Time struct {
			Completed int64 `json:"completed"`
		} `json:"time"`
	}
	_ = json.Unmarshal(turn.message.Data, &data)
	// Live transcripts can omit message times.
	ended := cmp.Or(turn.endedAt, data.Time.Completed, turn.message.TimeCreated, detail.Session.TimeUpdated)
	return ended == 0 || time.Since(time.UnixMilli(ended)) < recentSessionWindow
}

// skipUndeliverableFailure settles a failure without text when the plugin was
// downgraded below 1.11 after it was recorded. Retrying cannot succeed, and a
// dead letter would block the session's later turns.
func (m *Module) skipUndeliverableFailure(ctx context.Context, completion PluginSessionCompletion) (bool, error) {
	if completion.Text != "" || completion.Error == "" {
		return false, nil
	}
	if !m.failuresUnsupported(ctx, completion.PluginID) {
		return false, nil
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

// failuresUnsupported reports an enabled, granted plugin whose session version
// has no errors. Anything else is not known and decided at delivery.
func (m *Module) failuresUnsupported(ctx context.Context, pluginID string) bool {
	unsupported := false
	err := m.sessionCallbackAuthorization(ctx, pluginID, func(d plugins.Description, grants []string) error {
		if err := plugins.SessionAllowed(d, grants); err != nil {
			return err
		}
		unsupported = plugins.SessionErrorAllowed(d, grants) != nil
		return nil
	})
	return err == nil && unsupported
}
