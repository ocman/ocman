package prworkflow

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"time"

	"github.com/ocman/ocman/internal/platforms"
	log "github.com/sirupsen/logrus"
)

// A link relates a conversation's Ocman ID to a PR. Which platform the
// conversation runs on, and which execution receives its notices, is not part
// of that relation: it is resolved when a link is shown or a notice is sent.
//
// The hub resolves both from the conversation's switch history. A remote owner
// has no switch history for a hub conversation, so the hub tells it where the
// conversation runs now: with every PR request it names the conversation and
// its active execution, and after each switch it pushes the new execution. The
// owner keeps the latest pair as the conversation's delivery route.

// ownerCall marks an authenticated owner RPC and the hub conversation it
// names, if any. REST callers never carry it, so they cannot choose a storage
// key or change a delivery route.
type ownerCall struct{ conversation string }

type ownerCallKey struct{}

func withOwnerCall(ctx context.Context, conversation string) context.Context {
	return context.WithValue(ctx, ownerCallKey{}, ownerCall{conversation})
}

func ownerCallFrom(ctx context.Context) (ownerCall, bool) {
	call, ok := ctx.Value(ownerCallKey{}).(ownerCall)
	return call, ok
}

// target resolves the session a request names. On an owner RPC naming a hub
// conversation, the session is that conversation's active execution here:
// links are keyed by the conversation, and its notices go to the execution.
// An owner RPC naming the session as itself means the conversation runs as
// itself again, as after switching back to its first platform.
func (m *Module) target(w http.ResponseWriter, r *http.Request, id string) (Target, bool) {
	t, ok := m.d.Target(w, r, id)
	if !ok {
		return t, false
	}
	call, ok := ownerCallFrom(r.Context())
	if !ok {
		// The owner's own dashboard names the execution a hub conversation
		// runs as here; its links are the conversation's.
		if conversation, ok := m.routedConversation(r.Context(), t); ok {
			t.SessionID, t.Execution = conversation, t.SessionID
		}
		return t, true
	}
	var err error
	if call.conversation == "" || call.conversation == t.SessionID {
		err = m.clearRoute(r.Context(), t)
	} else {
		err = m.setRoute(r.Context(), call.conversation, t.Platform, t.SessionID)
	}
	if err != nil {
		http.Error(w, "Could not record the conversation's active execution", http.StatusInternalServerError)
		return Target{}, false
	}
	if call.conversation != "" {
		t.SessionID, t.Execution = call.conversation, t.SessionID
	}
	return t, true
}

// clearRoute drops a switched conversation's route once it runs as itself
// again. Links made while it ran elsewhere record that platform, so they
// record this one again: the route no longer says where the conversation is,
// and a later switch made on this owner must decide that. Most calls name a
// conversation without a route, so check before taking the writer.
func (m *Module) clearRoute(ctx context.Context, t Target) error {
	if _, _, ok := m.route(ctx, t.SessionID); !ok {
		return nil
	}
	tx, err := m.d.DB.SQL().BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `DELETE FROM pr_conversation_route WHERE session_id=?`, t.SessionID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE session_pull_request SET payload=json_set(payload, '$.platform', ?1) WHERE session_id=?2`, t.Platform, t.SessionID); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if m.d.Changed != nil {
		m.d.Changed(t.Platform, t.SessionID)
	}
	return nil
}

// setRoute records where a hub conversation's notices go on this owner. The
// first time it names an execution, links an earlier build stored under that
// execution are adopted into the conversation.
func (m *Module) setRoute(ctx context.Context, conversation, platform, execution string) error {
	if m.d.DB == nil {
		return sql.ErrConnDone
	}
	tx, err := m.d.DB.SQL().BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	result, err := tx.ExecContext(ctx, `INSERT INTO pr_conversation_route VALUES(?1,?2,?3) ON CONFLICT(session_id) DO UPDATE
		SET platform=excluded.platform, execution=excluded.execution WHERE platform<>excluded.platform OR execution<>excluded.execution`, conversation, platform, execution)
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil || n == 0 {
		return err
	}
	// A link the conversation already has wins over the execution's copy.
	adopted, err := tx.ExecContext(ctx, `UPDATE OR IGNORE session_pull_request SET session_id=?1, payload=json_set(payload, '$.sessionId', ?1) WHERE session_id=?2`, conversation, execution)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM session_pull_request WHERE session_id=?`, execution); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if n, _ := adopted.RowsAffected(); n > 0 && m.d.Changed != nil {
		m.d.Changed(platform, conversation)
	}
	return nil
}

// route reads a hub conversation's delivery route on this owner.
func (m *Module) route(ctx context.Context, conversation string) (platform, execution string, ok bool) {
	if m.d.DB == nil {
		return "", "", false
	}
	err := m.d.DB.ReadOnlySQL().QueryRowContext(ctx, `SELECT platform, execution FROM pr_conversation_route WHERE session_id=?`, conversation).Scan(&platform, &execution)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		log.WithError(err).WithField("sessionID", conversation).Warn("reading PR delivery route")
	}
	return platform, execution, err == nil
}

// routedConversation names the hub conversation t is the active execution of
// on this owner, if any.
func (m *Module) routedConversation(ctx context.Context, t Target) (string, bool) {
	if m.d.DB == nil {
		return "", false
	}
	var conversation string
	err := m.d.DB.ReadOnlySQL().QueryRowContext(ctx, `SELECT session_id FROM pr_conversation_route WHERE execution=? AND platform=? AND session_id<>execution`, t.SessionID, t.Platform).Scan(&conversation)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		log.WithError(err).WithField("sessionID", t.SessionID).Warn("reading PR delivery route")
	}
	return conversation, err == nil
}

// currentPlatform names the platform l's conversation is active on now.
func (m *Module) currentPlatform(ctx context.Context, l Link) string {
	if platform, _, ok := m.route(ctx, l.SessionID); ok {
		return platform
	}
	if m.d.Conversation != nil {
		if platform, _, err := m.d.Conversation(ctx, l.Platform, l.SessionID); err == nil && platform != "" {
			return platform
		}
	}
	return l.Platform
}

// deliveryTarget names the session that receives l's notices. Without a route
// it is the conversation itself; the hub resolves its active execution.
func (m *Module) deliveryTarget(ctx context.Context, l Link) Target {
	t := targetOf(l)
	if platform, execution, ok := m.route(ctx, l.SessionID); ok {
		t.Platform, t.SessionID = platform, execution
	}
	return t
}

// Switched runs after a platform switch commits. Links stay where they are.
// A remote owner learns the conversation's new execution now rather than at
// the next PR request, so its notices stop going to the retired execution.
// An unreachable owner learns it with the next PR request instead.
func (m *Module) Switched(ctx context.Context, root, platform, binding string) {
	if m.d.Changed != nil {
		m.d.Changed(platform, root)
	}
	owner, err := m.remote(Target{Platform: platform})
	if err != nil || owner == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	response, err := owner.PullRequestOperation(ctx, platforms.PullRequestRequest{Operation: "route", SessionID: binding, Conversation: root})
	if err = responseError(response, err); err != nil {
		log.WithError(err).WithFields(log.Fields{"platform": platform, "sessionID": root, "execution": binding}).Warn("sending PR delivery route to session owner")
	}
}
