package db

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/ocman/ocman/internal/analyticsdata"
)

const (
	// pendingMessageWindow is how old an unfinished message may be when it is
	// first seen and still be watched. Older ones were interrupted and never
	// complete; imported history is full of them. A watched message stays
	// watched, so whether it counts does not depend on when it was polled.
	pendingMessageWindow = 24 * time.Hour
	// openMessageGrace is how long a completion time without a finish reason
	// is not trusted yet. A Claude record carries the time of its last line, so
	// it looks completed while the reply still grows; some never get a reason.
	openMessageGrace = 10 * time.Minute
)

// LLMMessageCursor tracks which assistant messages were already returned. It
// follows storage order, because overlapping requests are stored out of
// creation order, and rows keep their rowid when they are updated.
//
// It covers the whole store rather than the sources this reader is scoped to:
// those register one by one after a start, and what they stored must not look
// new, or go unwatched, until they do.
type LLMMessageCursor struct {
	Since   int64   // messages over before this time are history
	Row     int64   // last stored rowid considered
	Pending []int64 // rowids of messages that had not finished yet
}

// newAssistantMessagesQuery materializes its candidates, so that SQLite seeks
// those rows instead of walking every stored message.
const newAssistantMessagesQuery = `WITH c AS MATERIALIZED (
		SELECT rowid AS row,instance_id,session_id,id FROM main.message WHERE rowid>?
		UNION SELECT rowid,instance_id,session_id,id FROM main.message WHERE rowid IN (SELECT value FROM json_each(?)))
	SELECT c.row,m.is_completed,m.completed_at,m.time_created,m.session_id,m.provider,m.model,m.cost,
	m.input_tokens,m.output_tokens,m.cache_read,m.cache_write,m.finish,m.duration_ms
	FROM c CROSS JOIN main.analytics_fact m ON m.instance_id=c.instance_id AND m.session_id=c.session_id AND m.id=c.id
	JOIN main.analytics_session s ON s.instance_id=m.instance_id AND s.id=m.session_id
	WHERE s.source_deleted=0 AND m.role='assistant' AND m.valid=1 AND m.instance_id NOT IN ` + helperInstances + ` ORDER BY c.row`

// unfinished reports whether a message may still change.
func unfinished(completed bool, completedAt int64, now time.Time) bool {
	return !completed && (completedAt == 0 || completedAt > now.Add(-openMessageGrace).UnixMilli())
}

// GetNewAssistantMessages returns each assistant message once, when it has
// completed. Analytics facts and counters come from the same retained
// projection.
func (d *DB) GetNewAssistantMessages(ctx context.Context, cursor LLMMessageCursor, now time.Time) ([]LLMMessageRow, LLMMessageCursor, error) {
	next := LLMMessageCursor{Since: cursor.Since}
	if err := d.reads().QueryRowContext(ctx, `SELECT COALESCE(max(rowid),0) FROM main.message`).Scan(&next.Row); err != nil {
		return nil, cursor, err
	}
	watching := make(map[int64]bool, len(cursor.Pending))
	for _, row := range cursor.Pending {
		watching[row] = true
	}
	pending, err := json.Marshal(append([]int64{}, cursor.Pending...))
	if err != nil {
		return nil, cursor, err
	}
	rows, err := d.reads().QueryContext(ctx, newAssistantMessagesQuery, cursor.Row, string(pending))
	if err != nil {
		return nil, cursor, err
	}
	defer rows.Close()
	oldest := now.Add(-pendingMessageWindow).UnixMilli()
	var result []LLMMessageRow
	for rows.Next() {
		var row LLMMessageRow
		var provider, model string
		var rowID, completedAt int64
		var completed bool
		if err := rows.Scan(&rowID, &completed, &completedAt, &row.TimeCreated, &row.SessionID, &provider, &model, &row.Cost,
			&row.InputTokens, &row.OutputTokens, &row.CacheReadTokens, &row.CacheWriteTokens, &row.StopReason, &row.DurationMs); err != nil {
			return nil, cursor, err
		}
		if unfinished(completed, completedAt, now) {
			if watching[rowID] || row.TimeCreated >= oldest {
				next.Pending = append(next.Pending, rowID)
			}
			continue
		}
		// Without a completion time, a message seen unfinished ended since.
		if completedAt == 0 && !watching[rowID] {
			completedAt = row.TimeCreated
		}
		if completedAt != 0 && completedAt <= cursor.Since {
			continue // history, possibly imported after the scanner started
		}
		row.Model = analyticsdata.ModelKey(provider, model)
		row.StopReason = strings.TrimSpace(row.StopReason)
		if row.StopReason == "" {
			row.StopReason = "none"
		}
		result = append(result, row)
	}
	if err := rows.Err(); err != nil {
		return nil, cursor, err
	}
	return result, next, nil
}

// GetLLMMessageCursor starts GetNewAssistantMessages after what is already
// stored, still watching requests that are running now.
func (d *DB) GetLLMMessageCursor(ctx context.Context, now time.Time) (LLMMessageCursor, error) {
	var cursor LLMMessageCursor
	if err := d.reads().QueryRowContext(ctx, `SELECT COALESCE(max(rowid),0),
		min(COALESCE((SELECT max(created_at) FROM main.message WHERE instance_id NOT IN `+helperInstances+`),0),?)
		FROM main.message`, now.UnixMilli()).Scan(&cursor.Row, &cursor.Since); err != nil {
		return LLMMessageCursor{}, err
	}
	rows, err := d.reads().QueryContext(ctx, `SELECT m.rowid,f.is_completed,f.completed_at
		FROM main.instance i CROSS JOIN main.analytics_fact f ON f.instance_id=i.id
		JOIN main.message m ON m.instance_id=f.instance_id AND m.session_id=f.session_id AND m.id=f.id
		WHERE f.role='assistant' AND f.time_created>=? ORDER BY m.rowid`, now.Add(-pendingMessageWindow).UnixMilli())
	if err != nil {
		return LLMMessageCursor{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var rowID, completedAt int64
		var completed bool
		if err := rows.Scan(&rowID, &completed, &completedAt); err != nil {
			return LLMMessageCursor{}, err
		}
		if unfinished(completed, completedAt, now) {
			cursor.Pending = append(cursor.Pending, rowID)
		}
	}
	return cursor, rows.Err()
}
