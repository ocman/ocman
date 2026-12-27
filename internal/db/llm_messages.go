package db

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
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
type LLMMessageCursor struct {
	Since   int64            // messages over before this time are history
	Start   int64            // last rowid stored when the cursor was created
	Started int64            // when the cursor was created
	Seen    map[string]int64 // last stored rowid considered, by source instance
	Pending []int64          // rowids of messages that had not finished yet
}

// newAssistantMessagesQuery materializes its candidates: joined directly, the
// view's instance filter makes SQLite walk every stored message instead.
const newAssistantMessagesQuery = `WITH c AS MATERIALIZED (
		SELECT rowid AS row,instance_id,session_id,id FROM main.message WHERE rowid>?
		UNION SELECT rowid,instance_id,session_id,id FROM main.message WHERE rowid IN (SELECT value FROM json_each(?))
		UNION SELECT rowid,instance_id,session_id,id FROM main.message
			WHERE instance_id IN (SELECT value FROM json_each(?)) AND role='assistant' AND created_at>=?)
	SELECT c.row,m.instance_id,m.is_completed,m.completed_at,
	m.time_created,m.session_id,m.provider,m.model,m.cost,
	m.input_tokens,m.output_tokens,m.cache_read,m.cache_write,m.finish,m.duration_ms
	FROM c CROSS JOIN history_fact m ON m.instance_id=c.instance_id AND m.session_id=c.session_id AND m.id=c.id
	JOIN session s ON s.instance_id=m.instance_id AND s.id=m.session_id
	WHERE m.role='assistant' AND m.valid=1 AND m.instance_id NOT IN ` + helperInstances + ` ORDER BY c.row`

// GetNewAssistantMessages returns each assistant message once, when it has
// completed. Analytics facts and counters come from the same retained
// projection. A source that became visible after the cursor was created is read
// from the start, as its rows can precede those already seen. What it had
// stored and finished by then is history, as for the other sources.
func (d *DB) GetNewAssistantMessages(ctx context.Context, cursor LLMMessageCursor, now time.Time) ([]LLMMessageRow, LLMMessageCursor, error) {
	var newest int64
	if err := d.reads().QueryRowContext(ctx, `SELECT COALESCE(max(rowid),0) FROM main.message`).Scan(&newest); err != nil {
		return nil, cursor, err
	}
	next := LLMMessageCursor{Since: cursor.Since, Start: cursor.Start, Started: cursor.Started, Seen: maps.Clone(cursor.Seen)}
	if next.Seen == nil {
		next.Seen = map[string]int64{}
	}
	after, added := newest, []string{}
	for _, instance := range d.instances {
		if seen, ok := cursor.Seen[instance]; ok {
			after = min(after, seen)
		} else {
			added = append(added, instance)
		}
		next.Seen[instance] = newest
	}
	if len(added) > 0 && len(cursor.Seen) > 0 {
		after = min(after, cursor.Start)
	}
	pending, err := json.Marshal(append([]int64{}, cursor.Pending...))
	if err != nil {
		return nil, cursor, err
	}
	addedJSON, err := json.Marshal(added)
	if err != nil {
		return nil, cursor, err
	}
	oldest := now.Add(-pendingMessageWindow).UnixMilli()
	rows, err := d.reads().QueryContext(ctx, newAssistantMessagesQuery, after, string(pending), string(addedJSON), oldest)
	if err != nil {
		return nil, cursor, err
	}
	defer rows.Close()
	var result []LLMMessageRow
	for rows.Next() {
		var row LLMMessageRow
		var instance, provider, model string
		var rowID, completedAt int64
		var completed bool
		if err := rows.Scan(&rowID, &instance, &completed, &completedAt, &row.TimeCreated, &row.SessionID, &provider, &model, &row.Cost,
			&row.InputTokens, &row.OutputTokens, &row.CacheReadTokens, &row.CacheWriteTokens, &row.StopReason, &row.DurationMs); err != nil {
			return nil, cursor, err
		}
		watched := slices.Contains(cursor.Pending, rowID)
		seen, known := cursor.Seen[instance]
		if known && rowID <= seen && !watched {
			continue // another source had to read from further back
		}
		if !completed && (completedAt == 0 || completedAt > now.Add(-openMessageGrace).UnixMilli()) {
			if watched || row.TimeCreated >= oldest {
				next.Pending = append(next.Pending, rowID)
			}
			continue
		}
		// Without a completion time, a message seen unfinished ended since.
		if completedAt == 0 && !watched {
			completedAt = row.TimeCreated
		}
		since := cursor.Since
		if !known && rowID <= cursor.Start {
			since = max(since, cursor.Started)
		}
		if completedAt != 0 && completedAt <= since {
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
	since, err := d.GetMaxMessageTime(ctx)
	if err != nil {
		return LLMMessageCursor{}, err
	}
	_, cursor, err := d.GetNewAssistantMessages(ctx, LLMMessageCursor{Since: since}, now)
	if err != nil {
		return LLMMessageCursor{}, err
	}
	for _, seen := range cursor.Seen {
		cursor.Start = max(cursor.Start, seen)
	}
	cursor.Started = now.UnixMilli()
	return cursor, nil
}
