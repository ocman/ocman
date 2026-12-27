package db

import (
	"context"
	"strings"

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

// GetNewAssistantMessages returns assistant rows after the scanner's high-water
// mark. Analytics facts and counters come from the same retained projection.
func (d *DB) GetNewAssistantMessages(ctx context.Context, since int64) ([]LLMMessageRow, int64, error) {
	rows, err := d.reads().QueryContext(ctx, `SELECT m.time_created,m.session_id,m.provider,m.model,m.cost,
		m.input_tokens,m.output_tokens,m.cache_read,m.cache_write,m.finish,m.duration_ms
		FROM history_fact m JOIN session s ON s.instance_id=m.instance_id AND s.id=m.session_id
		WHERE m.role='assistant' AND m.valid=1 AND m.instance_id NOT IN `+helperInstances+` AND m.time_created>? ORDER BY m.time_created,m.id`, since)
	if err != nil {
		return nil, since, err
	}
	defer rows.Close()
	var result []LLMMessageRow
	hwm := since
	for rows.Next() {
		var row LLMMessageRow
		var provider, model string
		if err := rows.Scan(&row.TimeCreated, &row.SessionID, &provider, &model, &row.Cost,
			&row.InputTokens, &row.OutputTokens, &row.CacheReadTokens, &row.CacheWriteTokens, &row.StopReason, &row.DurationMs); err != nil {
			return nil, since, err
		}
		row.Model = analyticsdata.ModelKey(provider, model)
		row.StopReason = strings.TrimSpace(row.StopReason)
		if row.StopReason == "" {
			row.StopReason = "none"
		}
		result = append(result, row)
		hwm = max(hwm, row.TimeCreated)
	}
	if err := rows.Err(); err != nil {
		return nil, since, err
	}
	return result, hwm, nil
}

// GetMaxMessageTime initializes the scanner without re-emitting old metrics.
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
