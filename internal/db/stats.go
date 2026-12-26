package db

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/ocman/ocman/internal/analyticsdata"
)

// effectiveCost prefers reported spend, falling back to API-equivalent cost.
func effectiveCost(reported, estimated float64) float64 {
	if reported > 0 {
		return reported
	}
	return estimated
}

// directoryWhere scopes queries to a directory and its descendants, without
// including sibling prefixes such as /repo/foobar when filtering /repo/foo.
func directoryWhere(dir string) (string, []interface{}) {
	if dir == "" {
		return "", nil
	}
	// Not LIKE: a path may contain its wildcards, and it ignores case.
	return "(s.directory = ? OR substr(s.directory, 1, length(?)) = ?)", []interface{}{dir, dir + "/", dir + "/"}
}

// sessionScopeWhere narrows session alias `s` to a directory prefix and to
// the instances of one machine (owner). Empty values leave that part open.
func sessionScopeWhere(dir, machine string) (string, []any) {
	clause, args := directoryWhere(dir)
	if machine == "" {
		return clause, args
	}
	if clause != "" {
		clause += ` AND `
	}
	return clause + `s.instance_id IN (SELECT id FROM instance WHERE owner_id=?)`, append(args, machine)
}

// pendingMessageWindow is how long an unfinished message stays watched. An
// interrupted request may never complete, so it is forgotten rather than
// looked up forever, and its usage is never reported.
const pendingMessageWindow = 24 * time.Hour

// LLMMessageCursor tracks which assistant messages were already returned. It
// follows storage order, because overlapping requests are stored out of
// creation order, and rows keep their rowid when they are updated.
type LLMMessageCursor struct {
	RowID   int64   // last stored message seen
	Since   int64   // messages over before this time are history
	Pending []int64 // rowids of messages that had not finished yet
}

// newAssistantMessagesQuery materializes its candidates: joined directly, the
// view's instance filter makes SQLite walk every stored message instead.
// A completion time counts too: a Claude turn can end without a finish reason.
const newAssistantMessagesQuery = `WITH c AS MATERIALIZED (
		SELECT rowid AS row,instance_id,session_id,id FROM main.message WHERE rowid>?
		UNION SELECT rowid,instance_id,session_id,id FROM main.message WHERE rowid IN (SELECT value FROM json_each(?)))
	SELECT c.row,m.is_completed OR m.completed_at>0,max(m.time_created,m.completed_at),
	m.time_created,m.session_id,m.provider,m.model,m.cost,
	m.input_tokens,m.output_tokens,m.cache_read,m.cache_write,m.finish,m.duration_ms
	FROM c CROSS JOIN history_fact m ON m.instance_id=c.instance_id AND m.session_id=c.session_id AND m.id=c.id
	JOIN session s ON s.instance_id=m.instance_id AND s.id=m.session_id
	WHERE m.role='assistant' AND m.valid=1 AND m.instance_id NOT IN ` + helperInstances + ` ORDER BY c.row`

// GetNewAssistantMessages returns each assistant message once, when it has
// completed. Analytics facts and counters come from the same retained projection.
func (d *DB) GetNewAssistantMessages(ctx context.Context, cursor LLMMessageCursor) ([]LLMMessageRow, LLMMessageCursor, error) {
	pending, err := json.Marshal(append([]int64{}, cursor.Pending...))
	if err != nil {
		return nil, cursor, err
	}
	rows, err := d.reads().QueryContext(ctx, newAssistantMessagesQuery, cursor.RowID, string(pending))
	if err != nil {
		return nil, cursor, err
	}
	defer rows.Close()
	var result []LLMMessageRow
	next := LLMMessageCursor{RowID: cursor.RowID, Since: cursor.Since}
	oldest := time.Now().Add(-pendingMessageWindow).UnixMilli()
	for rows.Next() {
		var row LLMMessageRow
		var provider, model string
		var rowID, endedAt int64
		var completed bool
		if err := rows.Scan(&rowID, &completed, &endedAt, &row.TimeCreated, &row.SessionID, &provider, &model, &row.Cost,
			&row.InputTokens, &row.OutputTokens, &row.CacheReadTokens, &row.CacheWriteTokens, &row.StopReason, &row.DurationMs); err != nil {
			return nil, cursor, err
		}
		next.RowID = max(next.RowID, rowID)
		if !completed {
			if row.TimeCreated >= oldest {
				next.Pending = append(next.Pending, rowID)
			}
			continue
		}
		if rowID > cursor.RowID && endedAt <= cursor.Since {
			continue // history imported after the scanner started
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
func (d *DB) GetLLMMessageCursor(ctx context.Context) (LLMMessageCursor, error) {
	var cursor LLMMessageCursor
	var err error
	if cursor.Since, err = d.GetMaxMessageTime(ctx); err != nil {
		return LLMMessageCursor{}, err
	}
	if err := d.reads().QueryRowContext(ctx, `SELECT COALESCE(max(rowid),0) FROM main.message`).Scan(&cursor.RowID); err != nil {
		return LLMMessageCursor{}, err
	}
	rows, err := d.reads().QueryContext(ctx, `SELECT c.rowid FROM history_fact m
		JOIN main.message c ON c.instance_id=m.instance_id AND c.session_id=m.session_id AND c.id=m.id
		WHERE m.role='assistant' AND m.is_completed=0 AND m.completed_at=0 AND m.time_created>=? AND m.instance_id NOT IN `+helperInstances,
		time.Now().Add(-pendingMessageWindow).UnixMilli())
	if err != nil {
		return LLMMessageCursor{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var rowID int64
		if err := rows.Scan(&rowID); err != nil {
			return LLMMessageCursor{}, err
		}
		cursor.Pending = append(cursor.Pending, rowID)
	}
	return cursor, rows.Err()
}

// GetMaxMessageTime returns the creation time of the newest stored message.
func (d *DB) GetMaxMessageTime(ctx context.Context) (int64, error) {
	var maxTime int64
	err := d.reads().QueryRowContext(ctx, `SELECT COALESCE(MAX(m.time_created), 0)
		FROM history_fact m JOIN session s ON s.instance_id=m.instance_id AND s.id=m.session_id WHERE m.instance_id NOT IN `+helperInstances).Scan(&maxTime)
	return maxTime, err
}

// GetNewHelperUsage returns side question usage stored after cursor. Helpers
// overlap, so one that started earlier can be stored later: the cursor follows
// the order rows were stored in, not their times. A row is never updated.
func (d *DB) GetNewHelperUsage(ctx context.Context, cursor int64) ([]LLMMessageRow, int64, error) {
	rows, err := d.reads().QueryContext(ctx, `SELECT m.rowid,f.time_created,s.parent_id,f.provider,f.model,f.cost,
		f.input_tokens,f.output_tokens,f.cache_read,f.cache_write
		FROM main.message m JOIN main.session s ON s.instance_id=m.instance_id AND s.id=m.session_id
		JOIN history_fact f ON f.instance_id=m.instance_id AND f.session_id=m.session_id AND f.id=m.id
		WHERE m.instance_id IN `+helperInstances+` AND m.rowid>? ORDER BY m.rowid`, cursor)
	if err != nil {
		return nil, cursor, err
	}
	defer rows.Close()
	var out []LLMMessageRow
	next := cursor
	for rows.Next() {
		row := LLMMessageRow{Helper: true}
		var provider, model string
		if err := rows.Scan(&next, &row.TimeCreated, &row.SessionID, &provider, &model, &row.Cost,
			&row.InputTokens, &row.OutputTokens, &row.CacheReadTokens, &row.CacheWriteTokens); err != nil {
			return nil, cursor, err
		}
		row.Model = analyticsdata.ModelKey(provider, model)
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return nil, cursor, err
	}
	return out, next, nil
}

// GetHelperUsageCursor starts GetNewHelperUsage after what is already stored.
func (d *DB) GetHelperUsageCursor(ctx context.Context) (cursor int64, err error) {
	err = d.reads().QueryRowContext(ctx, `SELECT COALESCE(max(rowid),0) FROM main.message WHERE instance_id IN `+helperInstances).Scan(&cursor)
	return cursor, err
}
