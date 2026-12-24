package db

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/ocman/ocman/internal/analyticsdata"
)

// pageRow is one request log row before pricing and session identity.
type pageRow struct {
	RequestLogEntry
	instance string
}

// requestRows returns one page of the filtered request log, most recent
// first, paginated in SQLite. groups are the window's filtered request groups;
// their raw agent/provider/model combinations express the agent/model filter
// with the same trimming and model-key rules as the summaries.
func (d *DB) requestRows(ctx context.Context, opts MetricsDashboardOptions, groups []dashboardGroup) ([]pageRow, error) {
	rows, _, err := d.filteredRequests(ctx, opts, groups)
	return rows, err
}

func (d *DB) filteredRequests(ctx context.Context, opts MetricsDashboardOptions, groups []dashboardGroup) ([]pageRow, int, error) {
	if len(groups) == 0 {
		return nil, 0, nil
	}
	query := `SELECT m.instance_id,m.id,m.session_id,m.time_created,m.agent,m.provider,m.model,m.cost,
		m.input_tokens,m.output_tokens,m.cache_read,m.cache_write,m.duration_ms,m.tokens_per_second,m.finish
		FROM history_fact m JOIN session s ON s.instance_id=m.instance_id AND s.id=m.session_id
		`
	where, args, err := requestWhere(opts, groups)
	if err != nil {
		return nil, 0, err
	}
	query += where
	if opts.RequestID != "" {
		query += ` AND m.id=?`
		args = append(args, opts.RequestID)
	}
	if opts.ExactDir != "" {
		query += ` AND s.directory=?`
		args = append(args, opts.ExactDir)
	}
	if opts.Search != "" {
		query += ` AND instr(lower(m.id||' '||s.title||' '||m.agent||' '||m.provider||'/'||m.model||' '||m.finish),lower(?))>0`
		args = append(args, opts.Search)
	}
	order := ""
	if opts.Slowest {
		query += ` AND m.duration_ms>0`
		order = "m.duration_ms DESC,"
	}
	var total int
	if opts.Search != "" || opts.Slowest || opts.ExactDir != "" {
		if err := d.reads().QueryRowContext(ctx, `SELECT count(*) FROM (`+query+`)`, args...).Scan(&total); err != nil {
			return nil, 0, err
		}
	}
	limit := int64(opts.RequestLimit)
	if limit <= 0 {
		limit = -1
	}
	// Session and source break ties: native message IDs are session-local.
	query += ` ORDER BY ` + order + `m.time_created DESC,m.id DESC,m.session_id DESC,m.instance_id DESC LIMIT ? OFFSET ?`
	args = append(args, limit, max(0, opts.RequestOffset))
	rows, err := d.reads().QueryContext(ctx, query, args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var out []pageRow
	for rows.Next() {
		var r pageRow
		var provider, model string
		if err := rows.Scan(&r.instance, &r.ID, &r.SessionID, &r.TimeCreated, &r.Agent, &provider, &model, &r.Cost,
			&r.InputTokens, &r.OutputTokens, &r.CacheReadTokens, &r.CacheWriteTokens, &r.DurationMs, &r.TokensPerSecond, &r.StopReason); err != nil {
			return nil, 0, err
		}
		r.Agent = strings.TrimSpace(r.Agent)
		r.Model = analyticsdata.ModelKey(provider, strings.TrimSpace(model))
		if r.StopReason == "" {
			r.StopReason = "none"
		}
		out = append(out, r)
	}
	return out, total, rows.Err()
}

// finishPage resolves session identity and prices each page row.
func finishPage(ctx context.Context, rows []pageRow, opts MetricsDashboardOptions) ([]RequestLogEntry, error) {
	out := make([]RequestLogEntry, len(rows))
	for i, row := range rows {
		r := row.RequestLogEntry
		if opts.SessionIdentity != nil {
			var err error
			if r.SessionID, err = opts.SessionIdentity(ctx, row.instance, r.SessionID); err != nil {
				return nil, err
			}
		}
		if opts.Pricing != nil {
			r.CalcCost = opts.Pricing.CalcCost(r.Model, r.InputTokens, r.OutputTokens, r.CacheReadTokens, r.CacheWriteTokens)
		}
		r.EffectiveCost = effectiveCost(r.Cost, r.CalcCost)
		out[i] = r
	}
	return out, nil
}

// groupCombos lists the distinct raw agent/provider/model values of groups.
func groupCombos(groups []dashboardGroup) [][3]string {
	seen := map[[3]string]bool{}
	var combos [][3]string
	for _, g := range groups {
		key := [3]string{g.rawAgent, g.provider, g.rawModel}
		if !seen[key] {
			seen[key] = true
			combos = append(combos, key)
		}
	}
	return combos
}

// GetStats returns aggregate statistics from retained history.
func (d *DB) GetStats(ctx context.Context) (*Stats, error) {
	r := &Stats{}
	// Helper usage counts as tokens and cost, never as a session.
	err := d.reads().QueryRowContext(ctx, `SELECT count(*) FILTER (WHERE instance_id NOT IN (SELECT id FROM instance WHERE platform='`+analyticsdata.HelperPlatform+`')),COALESCE(sum(instr(title,'@')>0),0),count(DISTINCT directory),
		COALESCE(sum(user_messages),0),COALESCE(sum(input_tokens),0),COALESCE(sum(output_tokens),0),COALESCE(sum(cost),0) FROM session`).
		Scan(&r.TotalSessions, &r.SubagentSessions, &r.TotalProjects, &r.TotalMessages, &r.TotalTokensIn, &r.TotalTokensOut, &r.TotalCost)
	return r, err
}

func requestWhere(opts MetricsDashboardOptions, groups []dashboardGroup) (string, []any, error) {
	query := `WHERE m.role='assistant' AND m.valid=1`
	var args []any
	if opts.Machine != "" {
		query += ` AND m.instance_id IN (SELECT id FROM instance WHERE owner_id=?)`
		args = append(args, opts.Machine)
	}
	if opts.Since > 0 {
		query += ` AND m.time_created>=?`
		args = append(args, opts.Since)
	}
	if opts.Until > 0 {
		query += ` AND m.time_created<?`
		args = append(args, opts.Until)
	}
	if clause, values := directoryWhere(opts.Dir); clause != "" {
		query += ` AND ` + clause
		args = append(args, values...)
	}
	if opts.AgentFilter != "" || opts.ModelFilter != "" {
		combos, err := json.Marshal(groupCombos(groups))
		if err != nil {
			return "", nil, err
		}
		query += ` AND EXISTS(SELECT 1 FROM json_each(?) c WHERE json_extract(c.value,'$[0]')=m.agent
			AND json_extract(c.value,'$[1]')=m.provider AND json_extract(c.value,'$[2]')=m.model)`
		args = append(args, string(combos))
	}
	return query, args, nil
}

func (d *DB) retryEvents(ctx context.Context, opts MetricsDashboardOptions, groups []dashboardGroup) (int, error) {
	if len(groups) == 0 {
		return 0, nil
	}
	where, args, err := requestWhere(opts, groups)
	if err != nil {
		return 0, err
	}
	var count int
	err = d.reads().QueryRowContext(ctx, `SELECT count(*) FROM main.part p INDEXED BY analytics_retry_events
 CROSS JOIN history_fact m JOIN session s ON s.instance_id=m.instance_id AND s.id=m.session_id `+where+`
 AND p.source_deleted=0 AND p.kind='retry' AND m.instance_id=p.instance_id AND m.session_id=p.session_id AND m.id=p.message_id`, args...).Scan(&count)
	return count, err
}

func (d *DB) machineOwners(ctx context.Context) (map[string]string, error) {
	rows, err := d.reads().QueryContext(ctx, `SELECT id,owner_id FROM instance`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := map[string]string{}
	for rows.Next() {
		var id, owner string
		if err := rows.Scan(&id, &owner); err != nil {
			return nil, err
		}
		result[id] = owner
	}
	return result, rows.Err()
}
