package statev2

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
)

// Keep the original v13 backfill unchanged; later migrations repair its values.
const sidebarAttentionSelectV13 = `SELECT s.instance_id,s.id,
 COALESCE(max(CASE WHEN m.role='assistant' THEN m.completed_at ELSE 0 END),0),
 COALESCE(max(CASE WHEN m.role='user' THEN m.created_at ELSE 0 END),0)
 FROM session s LEFT JOIN message m ON m.instance_id=s.instance_id AND m.session_id=s.id
 AND m.source_deleted=0 AND m.conversation_visible=1`

const sidebarAttentionSchema = `CREATE TABLE IF NOT EXISTS sidebar_attention (
 instance_id TEXT NOT NULL,session_id TEXT NOT NULL,last_turn_completed_at INTEGER NOT NULL,last_user_prompt_at INTEGER NOT NULL,
 PRIMARY KEY(instance_id,session_id),FOREIGN KEY(instance_id,session_id) REFERENCES session(instance_id,id) ON DELETE CASCADE
) WITHOUT ROWID;
INSERT OR REPLACE INTO sidebar_attention ` + sidebarAttentionSelectV13 + ` GROUP BY s.instance_id,s.id;`

// The aggregate's CASE expressions are shared by the full rebuild and the
// per-commit fold so the partial path never restates their semantics.
// A completed assistant request can be a tool step, not a completed turn.
// Match the terminal-message rules used by the native session projection.
const sidebarAttentionTurn = `CASE WHEN m.role='assistant'
  AND COALESCE(json_extract(m.extensions,'$.metadata.summary'),json_extract(m.extensions,'$.summary'),0)=0
  AND ((m.completed_at>0 AND m.finish NOT IN ('','tool-calls','unknown')) OR m.has_error=1 OR m.finish='error')
  THEN CASE WHEN m.completed_at>0 THEN m.completed_at ELSE m.created_at END ELSE 0 END`

const sidebarAttentionPrompt = `CASE WHEN m.role='user' THEN m.created_at ELSE 0 END`

const sidebarAttentionSelect = `SELECT s.instance_id,s.id,
 COALESCE(max(` + sidebarAttentionTurn + `),0),
 COALESCE(max(` + sidebarAttentionPrompt + `),0)
 FROM session s LEFT JOIN message m ON m.instance_id=s.instance_id AND m.session_id=s.id
 AND m.source_deleted=0 AND m.conversation_visible=1`

const sidebarAttentionTerminalRepair = `INSERT OR REPLACE INTO sidebar_attention ` + sidebarAttentionSelect + ` GROUP BY s.instance_id,s.id;`

// The batch's aggregate contribution reads the same expressions and filters
// as the full rebuild, but only seeks the named message identities. The
// CROSS JOIN pins json_each as the driver so the planner never trades the
// bounded id list for a session-wide scan of the conversation index.
const sidebarAttentionContributions = `SELECT COALESCE(max(` + sidebarAttentionTurn + `),0),COALESCE(max(` + sidebarAttentionPrompt + `),0) FROM json_each(?) e CROSS JOIN message m ON m.id=e.value WHERE m.instance_id=? AND m.session_id=? AND m.source_deleted=0 AND m.conversation_visible=1`

const sidebarAttentionFold = `UPDATE sidebar_attention SET
 last_turn_completed_at=max(last_turn_completed_at,?),last_user_prompt_at=max(last_user_prompt_at,?)
 WHERE instance_id=? AND session_id=?`

func refreshSidebarAttention(ctx context.Context, tx *sql.Tx, key Key) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO sidebar_attention `+sidebarAttentionSelect+`
	 WHERE s.instance_id=? AND s.id=? GROUP BY s.instance_id,s.id
	 ON CONFLICT(instance_id,session_id) DO UPDATE SET last_turn_completed_at=excluded.last_turn_completed_at,last_user_prompt_at=excluded.last_user_prompt_at`, key.InstanceID, key.SessionID)
	return err
}

// attentionFold is one message set's aggregate contribution at a point in
// time; commits capture it before and after the batch's upsert.
type attentionFold struct{ turn, prompt int64 }

func attentionContributions(ctx context.Context, tx *sql.Tx, key Key, ids string) (attentionFold, error) {
	var f attentionFold
	err := tx.QueryRowContext(ctx, sidebarAttentionContributions, ids, key.InstanceID, key.SessionID).Scan(&f.turn, &f.prompt)
	return f, err
}

// captureAttention reads what the messages contribute before they are written.
// It returns their identities for foldSidebarAttention. Attention depends only
// on message rows, so parts never add an identity.
func captureAttention(ctx context.Context, tx *sql.Tx, key Key, messages []Message) (string, attentionFold, error) {
	ids := make([]string, len(messages))
	for i, m := range messages {
		ids[i] = m.ID
	}
	raw, err := json.Marshal(ids)
	if err != nil {
		return "", attentionFold{}, err
	}
	before, err := attentionContributions(ctx, tx, key, string(raw))
	return string(raw), before, err
}

// foldSidebarAttention maintains attention from the commit batch alone. The
// aggregate is a maximum, so the fold equals a full rebuild whenever the
// batch's contribution only increased and the stored maxima are not stale;
// the batch's contribution alone then bounds every unchanged message. A
// shrink (hidden or removed message, summary flag, corrected timestamp), a
// stale or missing row, or a removal in the batch routes to the full scan.
func foldSidebarAttention(ctx context.Context, tx *sql.Tx, key Key, ids string, before attentionFold) error {
	var stored attentionFold
	err := tx.QueryRowContext(ctx, `SELECT last_turn_completed_at,last_user_prompt_at FROM sidebar_attention WHERE instance_id=? AND session_id=?`,
		key.InstanceID, key.SessionID).Scan(&stored.turn, &stored.prompt)
	if errors.Is(err, sql.ErrNoRows) || before.turn > stored.turn || before.prompt > stored.prompt {
		return refreshSidebarAttention(ctx, tx, key)
	}
	if err != nil {
		return err
	}
	after, err := attentionContributions(ctx, tx, key, ids)
	if err != nil || before.turn > after.turn || before.prompt > after.prompt {
		if err != nil {
			return err
		}
		return refreshSidebarAttention(ctx, tx, key)
	}
	_, err = tx.ExecContext(ctx, sidebarAttentionFold, after.turn, after.prompt, key.InstanceID, key.SessionID)
	return err
}
